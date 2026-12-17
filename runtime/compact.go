package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/fzxbl/mcp-toolify/selector"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// CompactGroup projects registrar tools bearing group=<Group> and operation=<alias>.
// Every member must match exactly one route. Entry names are virtual: authority
// comes from the original member, never from an allow on the entry alone.
type CompactGroup struct {
	Group, Package, Help, Description string
	Routes                            []CompactRoute
}
type CompactRoute struct {
	Name, Match, Description string
	Labels                   map[string]string
}

type compactMember struct {
	Operation   string `json:"operation"`
	Entry       string `json:"entry"`
	Description string `json:"description"`
	Risk        string `json:"risk,omitempty"`
	name        string
	labels      map[string]string
	schema      *jsonschema.Resolved
	route       *compactEntry
}
type compactEntry struct {
	labels  map[string]string
	members []*compactMember
	help    bool
}
type compactCatalog struct {
	onReject func(context.Context, *Call, *Result)
	hidden   map[string]bool
	entries  map[string]*compactEntry
}

// Capture only this server's synchronous registrar. Global Tools() may include
// tools from other servers or earlier launches with a different Match filter.
var compactRegistrations sync.Map // *mcp.Server -> *[]capturedTool
type capturedTool struct {
	tool  *mcp.Tool
	info  ToolInfo
	infer func() (*jsonschema.Schema, error)
}

func (r *Registry) registerCompact(registrar Registrar) {
	var tools []capturedTool
	compactRegistrations.Store(r.srv, &tools)
	defer compactRegistrations.Delete(r.srv)
	registrar(r.srv, r.opts)
	cat := &compactCatalog{hidden: map[string]bool{}, entries: map[string]*compactEntry{}}
	names := map[string]bool{}
	for _, t := range tools {
		if names[t.info.Name] {
			r.err = fmt.Errorf("compact: duplicate tool %s", t.info.Name)
			return
		}
		names[t.info.Name] = true
	}
	for _, g := range r.cfg.Compact {
		if err := cat.add(r.srv, g, tools, names); err != nil {
			r.err = fmt.Errorf("compact %s: %w", g.Group, err)
			return
		}
	}
	r.compact = cat
}

func (cat *compactCatalog) add(s *mcp.Server, g CompactGroup, tools []capturedTool, names map[string]bool) error {
	if g.Group == "" || g.Package == "" || len(g.Routes) == 0 {
		return fmt.Errorf("missing group, package or routes")
	}
	filters := make([]selector.Selector, len(g.Routes))
	entries := make([]*compactEntry, len(g.Routes))
	for i, route := range g.Routes {
		filter, err := selector.Parse(route.Match)
		if err != nil {
			return err
		}
		filters[i] = filter
		entries[i] = &compactEntry{}
	}
	help := &compactEntry{help: true}
	aliases := map[string]bool{}
	for _, t := range tools {
		if t.info.Pkg != g.Package || t.info.Labels["group"] != g.Group {
			continue
		}
		labels := t.info.AllLabels()
		op := labels["operation"]
		if op == "" || aliases[op] || cat.hidden[t.info.Name] {
			return fmt.Errorf("missing or duplicate operation on %s", t.info.Name)
		}
		aliases[op] = true
		idx := -1
		for i, f := range filters {
			if f.Match(labels) {
				if idx >= 0 {
					return fmt.Errorf("ambiguous route for %s", op)
				}
				idx = i
			}
		}
		if idx < 0 {
			return fmt.Errorf("no route for %s", op)
		}
		schema, ok := t.tool.InputSchema.(*jsonschema.Schema)
		if t.tool.InputSchema == nil {
			var err error
			schema, err = t.infer()
			if err != nil {
				return err
			}
		} else if !ok || schema == nil {
			return fmt.Errorf("%s needs explicit *jsonschema.Schema", op)
		}
		resolved, err := schema.Resolve(nil)
		if err != nil {
			return err
		}
		m := &compactMember{op, g.Routes[idx].Name, t.tool.Description, labels["risk"], t.info.Name, labels, resolved, entries[idx]}
		cat.hidden[m.name] = true
		entries[idx].members = append(entries[idx].members, m)
		help.members = append(help.members, m)
	}
	register := func(e *compactEntry, name, desc string, labels map[string]string, schema *jsonschema.Schema) error {
		if name == "" || names[name] {
			return fmt.Errorf("empty or duplicate entry %q", name)
		}
		names[name] = true
		if len(e.members) == 0 {
			return nil
		}
		info := ToolInfo{name, g.Package, labels}
		e.labels = info.AllLabels()
		setToolLabels(info)
		cat.entries[name] = e
		s.AddTool(&mcp.Tool{Name: name, Description: desc, InputSchema: schema}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			if !e.help {
				return ToolError(fmt.Errorf("unresolved compact entry")), nil
			}
			rule, _ := ctx.Value(compactRuleKey{}).(*tokenRule)
			return e.discover(rule, req.Params.Arguments), nil
		})
		return nil
	}
	slices.SortFunc(help.members, func(a, b *compactMember) int { return strings.Compare(a.Operation, b.Operation) })
	if err := register(help, g.Help, g.Description, map[string]string{"capability": "read", "risk": "none"}, InputSchema[compactHelp]()); err != nil {
		return err
	}
	for i, route := range g.Routes {
		if err := register(entries[i], route.Name, route.Description, route.Labels, AnyInputSchema[compactInput]()); err != nil {
			return err
		}
	}
	return nil
}

type compactRuleKey struct{}
type compactInput struct {
	Operation string         `json:"operation"`
	Params    map[string]any `json:"params"`
}
type compactHelp struct {
	Operation string `json:"operation,omitempty" jsonschema:"Exact operation for full params schema"`
	Query     string `json:"query,omitempty" jsonschema:"Search operation or description"`
	Service   string `json:"service,omitempty" jsonschema:"Filter by service"`
	Offset    int    `json:"offset,omitempty" jsonschema:"Next page offset"`
}

func (e *compactEntry) allows(rule *tokenRule, m *compactMember) bool {
	return rule != nil && !selector.MatchAny(rule.deny, e.labels) && rule.allows(m.labels)
}
func (cat *compactCatalog) visible(rule *tokenRule, t *mcp.Tool) bool {
	if rule == nil {
		return false
	}
	if cat.hidden[t.Name] {
		return false
	}
	e := cat.entries[t.Name]
	if e == nil {
		info, ok := LookupTool(t.Name)
		return ok && rule.allows(info.AllLabels())
	}
	for _, m := range e.members {
		if e.allows(rule, m) && cat.entries[m.Entry].allows(rule, m) {
			return true
		}
	}
	return false
}

// Resolve before plugins. Preserve the original JSON numbers and the trusted
// request metadata. The SDK validates again in its normal typed handler.
func (cat *compactCatalog) resolve(ctx context.Context, rule *tokenRule, c *Call) (context.Context, *Result) {
	deny := func(reason string) (context.Context, *Result) {
		logf(ctx, slog.LevelWarn, "[mcp] compact denied token=%s entry=%q reason=%s", ruleName(rule), c.Tool, reason)
		result := DenyResult(c, "compact", reason)
		if cat.onReject != nil {
			cat.onReject(ctx, c, result)
		}
		return ctx, result
	}
	if cat.hidden[c.Tool] {
		return deny("hidden tool; use compact entry")
	}
	e := cat.entries[c.Tool]
	if e == nil {
		return ctx, nil
	}
	if !cat.visible(rule, &mcp.Tool{Name: c.Tool}) {
		return deny("entry not available")
	}
	if e.help {
		return context.WithValue(ctx, compactRuleKey{}, rule), nil
	}
	var in map[string]json.RawMessage
	var op string
	if json.Unmarshal(c.Args, &in) != nil || len(in) != 2 || json.Unmarshal(in["operation"], &op) != nil || len(in["params"]) == 0 {
		return deny("expected operation and params")
	}
	for _, m := range e.members {
		if m.Operation != op || !e.allows(rule, m) {
			continue
		}
		var obj map[string]any
		if json.Unmarshal(in["params"], &obj) != nil || obj == nil {
			return deny("params must be an object")
		}
		c.SetMeta("compact.entry", c.Tool)
		c.SetMeta("compact.operation", op)
		if err := m.schema.Validate(obj); err != nil {
			return deny("invalid params for " + op + "; inspect help schema")
		}
		c.Tool, c.Args, c.Labels = m.name, in["params"], copyLabels(m.labels)
		return ctx, nil
	}
	return deny("operation not available on this entry")
}

// OnCompactReject reports admission failures to an audit sink without executing
// any downstream middleware (in particular, without sending an approval card).
func (r *Registry) OnCompactReject(fn func(context.Context, *Call, *Result)) {
	if r.compact != nil {
		r.compact.onReject = fn
	}
}
