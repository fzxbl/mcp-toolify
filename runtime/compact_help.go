package runtime

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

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
	m.keywords = " " + searchText(m.labels["keywords"]) + " "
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
	in.Query = strings.TrimSpace(in.Query)
	if in.ListAll && (in.Query != "" || in.Service != "" || in.Operation != "") {
		return ToolError(fmt.Errorf("INVALID_PARAMS: use list_all alone with pagination"))
	}
	if e.relaxedSearch && utf8.RuneCountInString(in.Query) > 256 {
		return ToolError(fmt.Errorf("INVALID_PARAMS: query exceeds 256 characters"))
	}
	if in.Operation != "" {
		m := e.byOperation[in.Operation]
		if !e.discoverable(rule, m) {
			return ToolError(fmt.Errorf("operation not available"))
		}
		return helpReply(map[string]any{"operation": m.Operation, "entry": m.Entry, "description": m.Description, "risk": m.Risk, "params_schema": m.schema.Schema()})
	}
	browse := in.Service == "" && in.Query == "" && !in.ListAll
	services := map[string]int{}
	var members []*compactMember
	for _, m := range e.members {
		if (in.Service == "" || in.Service == m.service) && e.discoverable(rule, m) {
			members = append(members, m)
			if browse {
				services[m.service]++
			}
		}
	}
	if browse {
		return helpReply(map[string]any{"services": services, "total": len(members)})
	}

	// Only registered aliases are exact matches. Ignore arguments in pasted
	// examples. Neither arguments nor aliases enter the execution resolver.
	name, _, _ := strings.Cut(in.Query, "(")
	name = strings.TrimSpace(name)
	query := searchText(in.Query)
	var matches []searchHit
	mode := "strict"
	if in.Query != "" && strings.TrimSpace(query) == "" {
		matches = []searchHit{}
	} else if m := e.byAlias[name]; m != nil && slices.Contains(members, m) {
		matches = []searchHit{{compactMember: m}}
	} else if e.relaxedSearch && qualifiedName.MatchString(name) {
		// Preserve prefix searches such as "pool.defrag" without broadening
		// unknown or inaccessible dotted names into unrelated operations.
		query = searchText(name)
		matches, mode = rankMembers(members, query, false)
	} else {
		matches, mode = rankMembers(members, query, e.relaxedSearch)
	}
	if in.Detail == "auto" && len(matches) > 1 && matches[0].searchName == query && matches[1].searchName != query {
		matches = matches[:1]
	}
	limit := e.pageSize
	if in.Limit > 0 {
		limit = in.Limit
	}
	start := min(in.Offset, len(matches))
	end := min(start+limit, len(matches))
	out := map[string]any{"operations": matches[start:end], "total": len(matches)}
	if end < len(matches) {
		out["next_offset"] = end
	}
	if in.Query != "" {
		out["match_mode"] = mode
		if len(matches) == 0 {
			out["match_mode"] = "none"
			out["hint"] = "未匹配到操作，请尝试单个业务词，或用空参数查看服务列表。"
		} else if mode == "relaxed" {
			out["hint"] = "已放宽匹配。请核对候选操作的用途，再用 operation 查看参数。"
		}
		if start == 0 && end > 0 {
			top := matches[0]
			if extra := top.labels["search_hint"]; extra != "" {
				hint, _ := out["hint"].(string)
				out["hint"] = hint + extra
			}
			var related []string
			for _, t := range top.related {
				if rule.allows(t.AllLabels()) {
					related = append(related, t.Name)
				}
			}
			if len(related) != 0 {
				out["related_tools"] = related
			}
		}
	}
	if !in.ListAll && in.Detail == "auto" && mode == "strict" && len(matches) == 1 && start == 0 {
		out["params_schema"] = matches[0].schema.Schema()
	}
	return helpReply(out)
}
