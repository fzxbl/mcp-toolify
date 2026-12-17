package runtime

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var searchSeparators = strings.NewReplacer(".", " ", "_", " ", "-", " ")

func searchText(s string) string {
	return strings.ToLower(searchSeparators.Replace(s))
}

func (m *compactMember) index() {
	m.service = m.labels["service"]
	if m.service == "" {
		var dotted bool
		m.service, _, dotted = strings.Cut(m.Operation, ".")
		if !dotted && m.labels["operation"] == "" {
			m.service = m.labels["pkg"]
		}
	}
	m.searchName = searchText(m.Operation)
	fields := slices.Sorted(maps.Keys(m.schema.Schema().Properties))
	m.search = searchText(strings.Join([]string{m.Operation, m.service, m.labels["keywords"], m.Description, strings.Join(fields, " ")}, " "))
}

func (m *compactMember) score(query string, terms []string) int {
	if query == "" {
		return 1
	}
	if m.searchName == query {
		return 100
	}
	if strings.Contains(m.searchName, query) {
		return 80
	}
	if strings.Contains(m.search, query) {
		return 50
	}
	if len(terms) == 0 {
		return 0
	}
	for _, term := range terms {
		if !strings.Contains(m.search, term) {
			return 0
		}
	}
	return 10
}

func helpReply(data map[string]any) *mcp.CallToolResult {
	b, err := json.Marshal(data)
	if err != nil {
		return ToolError(err)
	}
	res := TextResult(string(b)).Tool
	res.StructuredContent = data
	return res
}

func (e *compactEntry) discover(rule *tokenRule, raw json.RawMessage) *mcp.CallToolResult {
	var in compactHelp
	if len(raw) == 0 {
		raw = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || in.Offset < 0 || in.Limit < 0 || in.Limit > 100 || (in.Detail != "" && in.Detail != "auto" && in.Detail != "summary") {
		return ToolError(fmt.Errorf("INVALID_PARAMS: invalid help options"))
	}
	allowed := func(m *compactMember) bool { return m != nil && e.allows(rule, m) && m.route.allows(rule, m) }
	if in.Operation != "" {
		m := e.byOperation[in.Operation]
		if !allowed(m) {
			return ToolError(fmt.Errorf("operation not available"))
		}
		return helpReply(map[string]any{"operation": m.Operation, "entry": m.Entry, "description": m.Description, "risk": m.Risk, "params_schema": m.schema.Schema()})
	}
	query := searchText(strings.TrimSpace(in.Query))
	terms := strings.Fields(query)
	services := map[string]int{}
	matches := []*compactMember{}
	scores := map[*compactMember]int{}
	for _, m := range e.members {
		if !allowed(m) {
			continue
		}
		if in.Service == "" && query == "" {
			services[m.service]++
			continue
		}
		if in.Service != "" && in.Service != m.service {
			continue
		}
		if score := m.score(query, terms); score > 0 {
			scores[m] = score
			matches = append(matches, m)
		}
	}
	if in.Service == "" && query == "" {
		return helpReply(map[string]any{"services": services})
	}
	// Members already have deterministic operation order for ties.
	slices.SortStableFunc(matches, func(a, b *compactMember) int { return scores[b] - scores[a] })
	// A single exact operation (including "pool nodes" for "pool.nodes")
	// wins over incidental description matches in the opt-in detail mode.
	if in.Detail == "auto" && len(matches) > 1 && matches[0].searchName == query && matches[1].searchName != query {
		matches = matches[:1]
	}
	limit := e.pageSize
	if in.Limit > 0 {
		limit = in.Limit
	}
	start := min(in.Offset, len(matches))
	end := min(start+limit, len(matches))
	out := map[string]any{"operations": matches[start:end]}
	if end < len(matches) {
		out["next_offset"] = end
	}
	if in.Detail == "auto" && len(matches) == 1 && start == 0 {
		out["params_schema"] = matches[0].schema.Schema()
	}
	return helpReply(out)
}
