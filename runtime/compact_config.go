package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/fzxbl/mcp-toolify/selector"
)

// CompactPolicy controls the public view of registrar tools. An explicit Go
// policy overrides [compact] in TOML. Without either, Config.Compact is used.
type CompactPolicy struct {
	GroupBy        string         `toml:"group_by"`
	Mode           string         `toml:"mode"` // off, groups, auto
	Match          string         `toml:"match"`
	Exclude        []string       `toml:"exclude"`
	MinTools       int            `toml:"min_tools"`
	MinSchemaBytes int            `toml:"min_schema_bytes"`
	PageSize       int            `toml:"page_size"`
	Routes         []CompactRoute `toml:"routes"`
	Groups         []CompactGroup `toml:"groups"`
}

// CompactGroup combines package, group label and match with AND. Name controls
// the public prefix, independent of the original labels used for authorization.
type CompactGroup struct {
	RelaxedSearch bool           `toml:"relaxed_search"` // enable ranked fallback for natural-language queries
	Name          string         `toml:"name"`
	Package       string         `toml:"package"`
	Group         string         `toml:"group"`
	Match         string         `toml:"match"`
	Exclude       []string       `toml:"exclude"`
	Help          string         `toml:"help"`
	Description   string         `toml:"description"`
	Routes        []CompactRoute `toml:"routes"`
}

// CompactRoute.Name is an exact public name. Use {group} in shared templates.
type CompactRoute struct {
	Name        string            `toml:"name"`
	Match       string            `toml:"match"`
	Description string            `toml:"description"`
	Labels      map[string]string `toml:"labels"`
}

func defaultRoutes() []CompactRoute {
	return []CompactRoute{
		{Name: "{group}__read", Match: "capability=read,risk=none", Description: "Read {group} data. See {help} for operation and params.", Labels: map[string]string{"capability": "read", "risk": "none"}},
		{Name: "{group}__write", Match: "capability=write,risk=high", Description: "Modify {group} data. Inspect {help} before calling. Check status before retrying.", Labels: map[string]string{"capability": "write", "risk": "high"}},
	}
}

func (r *Registry) compactPolicy() (*CompactPolicy, error) {
	var file struct {
		Compact *CompactPolicy `toml:"compact"`
	}
	if err := r.Config(&file); err != nil {
		return nil, err
	}
	p := file.Compact
	if r.cfg.CompactPolicy != nil {
		p = r.cfg.CompactPolicy
	}
	if p == nil {
		if len(r.cfg.Compact) == 0 {
			return nil, nil
		}
		p = &CompactPolicy{Groups: r.cfg.Compact}
	}
	cfg := *p
	if cfg.Mode == "" && len(cfg.Groups) > 0 {
		cfg.Mode = "groups"
	}
	switch cfg.Mode {
	case "off":
		return nil, nil
	case "groups":
		if len(cfg.Groups) == 0 {
			return nil, fmt.Errorf("compact: groups mode requires [[compact.groups]]")
		}
	case "auto":
	default:
		return nil, fmt.Errorf("compact: expected mode off, groups or auto, got %q", cfg.Mode)
	}
	if cfg.MinTools < 0 || cfg.MinSchemaBytes < 0 || cfg.PageSize < 0 || cfg.PageSize > 100 {
		return nil, fmt.Errorf("compact: thresholds must be nonnegative and page_size must be 1..100 or 0 for default")
	}
	if cfg.GroupBy == "" {
		cfg.GroupBy = "group"
	}
	if err := selector.ValidateLabelKey(cfg.GroupBy); err != nil {
		return nil, fmt.Errorf("compact group_by: %w", err)
	}
	if cfg.PageSize == 0 {
		cfg.PageSize = 10
	}
	if cfg.MinTools == 0 && cfg.MinSchemaBytes == 0 {
		cfg.MinTools = 8
		cfg.MinSchemaBytes = 8192
	}
	if len(cfg.Routes) == 0 {
		cfg.Routes = defaultRoutes()
	}
	return &cfg, nil
}

var compactName = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,128}$`)

type compactPlan struct {
	group   CompactGroup
	match   selector.Selector
	exclude []selector.Selector
	filters []selector.Selector
	members []plannedMember
}

type plannedMember struct {
	capturedTool
	routeIndex int
}

func compileGroup(g CompactGroup, routes []CompactRoute) (*compactPlan, error) {
	if g.Name == "" {
		g.Name = g.Package
	}
	if g.Name == "" {
		g.Name = g.Group
	}
	if !compactName.MatchString(g.Name) {
		return nil, fmt.Errorf("invalid compact group name %q", g.Name)
	}
	if g.Help == "" {
		g.Help = g.Name + "__help"
	}
	if g.Description == "" {
		g.Description = "Discover " + g.Name + " operations. Use {} for services, service or query to search, operation for params_schema and entry."
	}
	if len(g.Routes) == 0 {
		g.Routes = routes
	}
	g.Routes = slices.Clone(g.Routes)
	plan := &compactPlan{}
	var err error
	if plan.match, err = selector.Parse(g.Match); err != nil {
		return nil, err
	}
	if plan.exclude, err = parseSelectors(g.Exclude); err != nil {
		return nil, err
	}
	expand := strings.NewReplacer("{group}", g.Name, "{help}", g.Help)
	names := map[string]bool{g.Help: true}
	if !compactName.MatchString(g.Help) {
		return nil, fmt.Errorf("invalid help name %q", g.Help)
	}
	for i := range g.Routes {
		route := &g.Routes[i]
		route.Name = expand.Replace(route.Name)
		if names[route.Name] || !compactName.MatchString(route.Name) {
			return nil, fmt.Errorf("invalid or duplicate entry %q", route.Name)
		}
		names[route.Name] = true
		if route.Description == "" {
			route.Description = "Execute {group} operations. See {help} for operation and params."
		}
		route.Description = expand.Replace(route.Description)
		f, err := selector.Parse(route.Match)
		if err != nil {
			return nil, err
		}
		plan.filters = append(plan.filters, f)
	}
	plan.group = g
	return plan, nil
}

func (p *compactPlan) selectTool(t capturedTool, labels map[string]string, strict bool) error {
	idx := -1
	for i, f := range p.filters {
		if f.Match(labels) {
			if idx >= 0 {
				return fmt.Errorf("ambiguous routes for %s in %s", t.info.Name, p.group.Name)
			}
			idx = i
		}
	}
	if idx < 0 {
		if strict {
			return fmt.Errorf("no route for %s in %s", t.info.Name, p.group.Name)
		}
		logf(context.Background(), slog.LevelWarn, "[mcp] compact: keeping %s standalone (no matching route)", t.info.Name)
		return nil
	}
	p.members = append(p.members, plannedMember{t, idx})
	return nil
}

func (p *compactPlan) meetsThreshold(cfg *CompactPolicy) (bool, error) {
	used := map[int]bool{}
	for _, m := range p.members {
		used[m.routeIndex] = true
	}
	if len(p.members) <= 1+len(used) {
		return false, nil
	}
	if cfg.MinTools > 0 && len(p.members) >= cfg.MinTools {
		return true, nil
	}
	if cfg.MinSchemaBytes > 0 {
		size := 0
		for _, m := range p.members {
			s, err := m.inputSchema()
			if err != nil {
				return false, err
			}
			data, err := json.Marshal(s)
			if err != nil {
				return false, err
			}
			size += len(data)
			if size >= cfg.MinSchemaBytes {
				return true, nil
			}
		}
	}
	return false, nil
}

// Explicit groups take priority; exclusions leave a tool standalone, even in
// auto mode. All decisions use the original tool's labels, never route labels.
func (cfg *CompactPolicy) plan(tools []capturedTool) ([]*compactPlan, error) {
	match, err := selector.Parse(cfg.Match)
	if err != nil {
		return nil, err
	}
	exclude, err := parseSelectors(cfg.Exclude)
	if err != nil {
		return nil, err
	}
	var plans []*compactPlan
	for _, g := range cfg.Groups {
		if g.Package == "" && g.Group == "" && strings.TrimSpace(g.Match) == "" {
			return nil, fmt.Errorf("group %q requires package, group or match", g.Name)
		}
		p, err := compileGroup(g, cfg.Routes)
		if err != nil {
			return nil, err
		}
		plans = append(plans, p)
	}
	auto := map[string]*compactPlan{}
	// Validate shared selectors even when no tools pass registration filters.
	for _, route := range cfg.Routes {
		if route.Name == "" {
			return nil, fmt.Errorf("missing shared route name")
		}
		if _, err := selector.Parse(route.Match); err != nil {
			return nil, err
		}
	}
	for _, t := range tools {
		labels := t.info.AllLabels()
		if labels["compact"] == "false" || !match.Match(labels) || selector.MatchAny(exclude, labels) {
			continue
		}
		var selected *compactPlan
		excluded := false
		for _, p := range plans {
			g := p.group
			if (g.Package != "" && g.Package != t.info.Pkg) || (g.Group != "" && g.Group != labels["group"]) || !p.match.Match(labels) {
				continue
			}
			if selector.MatchAny(p.exclude, labels) {
				excluded = true
				continue
			}
			if selected != nil {
				return nil, fmt.Errorf("tool %s matches multiple compact groups %s and %s", t.info.Name, selected.group.Name, g.Name)
			}
			selected = p
		}
		if selected != nil {
			if err := selected.selectTool(t, labels, true); err != nil {
				return nil, err
			}
			continue
		}
		if excluded || cfg.Mode != "auto" {
			continue
		}
		if _, routed := ownerRoutedParam(t.info.Name); routed {
			continue
		}
		key := labels[cfg.GroupBy]
		if key == "" {
			key = t.info.Pkg
		}
		if key == "" {
			return nil, fmt.Errorf("cannot determine group for %s: missing %s and pkg", t.info.Name, cfg.GroupBy)
		}
		if auto[key] == nil {
			p, err := compileGroup(CompactGroup{Name: key}, cfg.Routes)
			if err != nil {
				return nil, err
			}
			auto[key] = p
		}
		if err := auto[key].selectTool(t, labels, false); err != nil {
			return nil, err
		}
	}
	for _, key := range slices.Sorted(maps.Keys(auto)) {
		p := auto[key]
		ok, err := p.meetsThreshold(cfg)
		if err != nil {
			return nil, err
		}
		if ok {
			plans = append(plans, p)
		}
	}
	return plans, nil
}

func operationFor(info ToolInfo) string {
	if op := info.Labels["operation"]; op != "" {
		return op
	}
	op := strings.TrimPrefix(info.Name, info.Pkg+"__")
	if service := info.Labels["service"]; service != "" {
		return service + "." + strings.TrimPrefix(op, service+"_")
	}
	return op
}
