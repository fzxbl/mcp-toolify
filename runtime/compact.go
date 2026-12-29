package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/fzxbl/mcp-toolify/selector"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type compactMember struct {
	Operation                   string `json:"operation"`
	Entry                       string `json:"entry"`
	Description                 string `json:"description"`
	Risk                        string `json:"risk,omitempty"`
	name                        string
	labels                      map[string]string
	schema                      *jsonschema.Resolved
	route                       *compactEntry
	decode                      func(json.RawMessage) error
	service, searchName, search string
	keywords                    string
	related                     []ToolInfo
}
type compactEntry struct {
	labels        map[string]string
	members       []*compactMember
	help          bool
	pageSize      int
	byOperation   map[string]*compactMember
	byAlias       map[string]*compactMember
	relaxedSearch bool
}
type compactCatalog struct {
	capturing bool
	tools     []capturedTool
	conflict  string
	onReject  func(context.Context, *Call, *Result)
	hidden    map[string]bool
	entries   map[string]*compactEntry
}

// Capture only this server's synchronous registrar. Global Tools() may include
// tools from other servers or earlier launches with a different Match filter.
var compactRegistrations sync.Map // *mcp.Server -> *compactCatalog until build/stop
type capturedTool struct {
	tool        *mcp.Tool
	info        ToolInfo
	decode      func(json.RawMessage) error
	inputSchema func() (*jsonschema.Schema, error)
}

// Match the SDK's schema inference for pointers, any and explicit schemas.
func compactInputSchema[In any](tool *mcp.Tool) (*jsonschema.Schema, error) {
	if tool.InputSchema != nil {
		if schema, ok := tool.InputSchema.(*jsonschema.Schema); ok {
			return schema, nil
		}
		b, err := json.Marshal(tool.InputSchema)
		if err != nil {
			return nil, err
		}
		var schema jsonschema.Schema
		if err := json.Unmarshal(b, &schema); err != nil {
			return nil, err
		}
		return &schema, nil
	}
	typ := reflect.TypeFor[In]()
	if typ == reflect.TypeFor[any]() {
		return &jsonschema.Schema{Type: "object"}, nil
	}
	if typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	return jsonschema.ForType(typ, nil)
}

func (r *Registry) registerCompact(registrar Registrar, cfg *CompactPolicy) {
	cat := &compactCatalog{capturing: true, hidden: map[string]bool{}, entries: map[string]*compactEntry{}}
	compactRegistrations.Store(r.srv, cat)
	// Keep names reserved while plugins install additional tools.
	r.OnStop(func() { compactRegistrations.Delete(r.srv) })
	registrar(r.srv, r.opts)
	cat.capturing = false
	tools := cat.tools
	cat.tools = nil
	names := map[string]bool{}
	for _, t := range tools {
		if names[t.info.Name] {
			r.err = fmt.Errorf("compact: duplicate tool %s", t.info.Name)
			return
		}
		names[t.info.Name] = true
	}
	plans, err := cfg.plan(tools)
	if err != nil {
		r.err = fmt.Errorf("compact: %w", err)
		return
	}
	for _, plan := range plans {
		if err := cat.add(r.srv, plan, names, cfg.PageSize); err != nil {
			r.err = fmt.Errorf("compact %s: %w", plan.group.Name, err)
			return
		}
	}
	// Cross-reference only standalone tools from this same registrar.
	standalone := map[string]ToolInfo{}
	for _, t := range tools {
		if !cat.hidden[t.info.Name] {
			standalone[t.info.Name] = t.info
		}
	}
	for _, e := range cat.entries {
		if !e.help {
			continue
		}
		for _, m := range e.members {
			for _, name := range strings.Fields(m.labels["related_tools"]) {
				if info, ok := standalone[name]; ok {
					m.related = append(m.related, info)
				}
			}
		}
	}
	logf(context.Background(), slog.LevelInfo, "[mcp] compact: mode=%s members=%d entries=%d", cfg.Mode, len(cat.hidden), len(cat.entries))
	r.compact = cat
}

func (cat *compactCatalog) add(s *mcp.Server, plan *compactPlan, names map[string]bool, pageSize int) error {
	g := plan.group
	entries := make([]*compactEntry, len(g.Routes))
	for i := range entries {
		entries[i] = &compactEntry{byOperation: map[string]*compactMember{}}
	}
	help := &compactEntry{
		help: true, pageSize: pageSize, relaxedSearch: g.RelaxedSearch,
		byOperation: map[string]*compactMember{}, byAlias: map[string]*compactMember{},
	}
	for _, t := range plan.members {
		labels := t.info.AllLabels()
		op := operationFor(t.info)
		if op == "" || help.byOperation[op] != nil {
			return fmt.Errorf("missing or duplicate operation %q on %s", op, t.info.Name)
		}
		schema, err := t.inputSchema()
		if err != nil {
			return fmt.Errorf("%s: %w", op, err)
		}
		resolved, err := schema.Resolve(&jsonschema.ResolveOptions{ValidateDefaults: true})
		if err != nil {
			return fmt.Errorf("%s: %w", op, err)
		}
		route := entries[t.routeIndex]
		m := &compactMember{
			Operation: op, Entry: g.Routes[t.routeIndex].Name,
			Description: t.tool.Description, Risk: labels["risk"],
			name: t.info.Name, labels: labels, schema: resolved, route: route, decode: t.decode,
		}
		m.index()
		for _, alias := range strings.Fields(labels["search_alias"]) {
			if prev := help.byAlias[alias]; prev != nil && prev != m {
				return fmt.Errorf("duplicate search alias %q", alias)
			}
			help.byAlias[alias] = m
		}
		cat.hidden[m.name] = true
		for _, e := range []*compactEntry{route, help} {
			e.members = append(e.members, m)
			e.byOperation[op] = m
		}
	}
	for alias, m := range help.byAlias {
		if other := help.byOperation[alias]; other != nil && other != m {
			return fmt.Errorf("search alias %q shadows an operation", alias)
		}
	}
	register := func(e *compactEntry, name, desc string, labels map[string]string, schema *jsonschema.Schema) error {
		if len(e.members) == 0 {
			return nil
		}
		if name == "" || names[name] {
			return fmt.Errorf("empty or duplicate entry %q", name)
		}
		names[name] = true

		pkg := g.Package
		if pkg == "" {
			pkg = g.Name
		}
		info := ToolInfo{name, pkg, labels}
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
	ListAll   bool   `json:"list_all,omitempty" jsonschema:"Page through all visible operations instead of listing services"`
	Operation string `json:"operation,omitempty" jsonschema:"Exact operation for full params schema"`
	Query     string `json:"query,omitempty" jsonschema:"Search names, aliases, descriptions, keywords and parameters"`
	Service   string `json:"service,omitempty" jsonschema:"Filter by service"`
	Limit     int    `json:"limit,omitempty" jsonschema:"Maximum summaries for this page (1-100)"`
	Detail    string `json:"detail,omitempty" jsonschema:"auto includes params_schema for a unique strict result; default summary"`
	Offset    int    `json:"offset,omitempty" jsonschema:"Next page offset"`
}

func (e *compactEntry) allows(rule *tokenRule, m *compactMember) bool {
	// 受托请求只允许已签名的原始工具名，不允许汇聚入口在验签后改写。
	return rule != nil && rule.delegator == nil && !selector.MatchAny(rule.deny, e.labels) && rule.allows(m.labels)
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
	if e.help {
		if !cat.visible(rule, &mcp.Tool{Name: c.Tool}) {
			return deny("entry not available")
		}
		return context.WithValue(ctx, compactRuleKey{}, rule), nil
	}
	invalid := func(reason string) (context.Context, *Result) {
		c.SetMeta("compact.error", "INVALID_PARAMS")
		res := &Result{Tool: ToolError(fmt.Errorf("INVALID_PARAMS: %s", reason))}
		if cat.onReject != nil {
			cat.onReject(ctx, c, res)
		}
		return ctx, res
	}
	var in map[string]json.RawMessage
	var op string
	if json.Unmarshal(c.Args, &in) != nil || len(in) != 2 || json.Unmarshal(in["operation"], &op) != nil || op == "" || len(in["params"]) == 0 {
		return invalid("expected operation and params")
	}
	m := e.byOperation[op]
	if m == nil || !e.allows(rule, m) {
		return deny("operation not available on this entry")
	}
	c.SetMeta("compact.entry", c.Tool)
	c.SetMeta("compact.operation", op)
	raw := in["params"]
	var obj map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&obj) != nil || obj == nil {
		return invalid("params must be an object")
	}
	for _, key := range m.schema.Schema().Required {
		if _, ok := obj[key]; !ok {
			return invalid("missing required field " + key + " for " + op)
		}
	}
	// Never echo validation errors: they may include raw argument values.
	normalizeNumbers(obj)
	if err := m.schema.ApplyDefaults(&obj); err != nil {
		return invalid("invalid defaults for " + op)
	}
	if err := m.schema.Validate(obj); err != nil {
		return invalid("invalid params for " + op + "; inspect help schema")
	}
	if err := m.decode(raw); err != nil {
		// Like the SDK, allow 1.0 and 1e2 for integer fields. Only retry
		// against the normalized instance, never replace the actual raw arguments.
		normalized, err := json.Marshal(obj)
		if err != nil || m.decode(normalized) != nil {
			return invalid("cannot decode params for " + op + "; check field types and numeric ranges")
		}
	}
	c.Tool, c.Args, c.Labels = m.name, raw, copyLabels(m.labels)
	return ctx, nil
}

// jsonschema treats json.Number as a string. Keep integer identifiers precise
// when validating the decoded copy; the SDK still receives the original bytes.
func normalizeNumbers(v any) any {
	switch n := v.(type) {
	case map[string]any:
		for k, x := range n {
			n[k] = normalizeNumbers(x)
		}
	case []any:
		for i, x := range n {
			n[i] = normalizeNumbers(x)
		}
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i
		}
		if u, err := strconv.ParseUint(n.String(), 10, 64); err == nil {
			return u
		}
		f, err := n.Float64()
		if err != nil {
			return n
		}
		return f
	}
	return v
}

func (cat *compactCatalog) validateRegistrations() error {
	if cat.conflict != "" {
		return fmt.Errorf("compact: duplicate tool or entry %q", cat.conflict)
	}
	// Owner forwarding reads the outer tool name and its top-level arguments
	// before the compact envelope is unpacked.
	for name := range cat.hidden {
		if _, ok := ownerRoutedParam(name); ok {
			return fmt.Errorf("compact: owner-routed tool %s must remain standalone (exclude name=%s)", name, name)
		}
	}
	return nil
}

// The SDK paginates before middleware runs. Skip pages containing only hidden
// members inside the plugin chain, so a list request still creates one audit event.
func (cat *compactCatalog) skipHiddenPages(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		list, ok := req.(*mcp.ListToolsRequest)
		if !ok || method != "tools/list" {
			return next(ctx, method, req)
		}
		for {
			result, err := next(ctx, method, list)
			page, ok := result.(*mcp.ListToolsResult)
			if err != nil || !ok || page == nil {
				return result, err
			}
			visible := make([]*mcp.Tool, 0, len(page.Tools))
			for _, t := range page.Tools {
				if !cat.hidden[t.Name] {
					visible = append(visible, t)
				}
			}
			if len(visible) > 0 || page.NextCursor == "" {
				page.Tools = visible
				return page, nil
			}
			copyReq := *list
			params := mcp.ListToolsParams{}
			if list.Params != nil {
				params = *list.Params
			}
			params.Cursor = page.NextCursor
			copyReq.Params = &params
			list = &copyReq
		}
	}
}

// OnCompactReject reports admission failures to an audit sink without executing
// any downstream middleware (in particular, without sending an approval card).
func (r *Registry) OnCompactReject(fn func(context.Context, *Call, *Result)) {
	if r.compact != nil {
		r.compact.onReject = fn
	}
}
