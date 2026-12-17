package runtime

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func (e *compactEntry) discover(rule *tokenRule, raw json.RawMessage) *mcp.CallToolResult {
	var in compactHelp
	if len(raw) == 0 {
		raw = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || in.Offset < 0 {
		return ToolError(fmt.Errorf("invalid help options"))
	}
	reply := func(data map[string]any) *mcp.CallToolResult {
		b, err := json.Marshal(data)
		if err != nil {
			return ToolError(err)
		}
		res := TextResult(string(b)).Tool
		res.StructuredContent = data
		return res
	}
	query := strings.ToLower(in.Query)
	services := map[string]int{}
	matches := []*compactMember{}
	for _, m := range e.members {
		if !e.allows(rule, m) || !m.route.allows(rule, m) {
			continue
		}
		if in.Operation != "" {
			if m.Operation == in.Operation {
				return reply(map[string]any{"operation": m.Operation, "entry": m.Entry, "description": m.Description, "risk": m.Risk, "params_schema": m.schema.Schema()})
			}
			continue
		}
		service, _, _ := strings.Cut(m.Operation, ".")
		services[service]++
		if in.Service != "" && in.Service != service {
			continue
		}
		if strings.Contains(strings.ToLower(m.Operation+" "+m.Description), query) {
			matches = append(matches, m)
		}
	}
	if in.Operation != "" {
		return ToolError(fmt.Errorf("operation not available"))
	}
	if in.Service == "" && in.Query == "" {
		return reply(map[string]any{"services": services})
	}
	start := min(in.Offset, len(matches))
	end := min(start+10, len(matches))
	out := map[string]any{"operations": matches[start:end]}
	if end < len(matches) {
		out["next_offset"] = end
	}
	return reply(out)
}
