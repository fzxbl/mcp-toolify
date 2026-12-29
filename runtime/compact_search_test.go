package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestCompactSearch(t *testing.T) {
	const cfg = `
[[tokens]]
token="t-filter"
name="filtered"
applicant="tester"
allow=[""]
deny=["name=demo__write", "name=queue", "name=disabled"]
[compact]
mode="groups"
[[compact.groups]]
package="demo"
relaxed_search=true
`
	r := newCompactTestRegistry(t, cfg, func(s *mcp.Server, _ RegisterOptions) {
		for _, spec := range []struct{ name, desc, cap, risk string }{
			{"nodes", "查看工作节点负载", "read", "none"},
			{"pools", "资源池容量", "read", "none"},
			{"erase", "移除全部工作节点", "write", "high"},
		} {
			labels := map[string]string{"capability": spec.cap, "risk": spec.risk, "operation": "res." + spec.name, "search_alias": "client.resources." + spec.name}
			if spec.name == "nodes" {
				labels["keywords"] = "排队 pending"
				labels["related_tools"] = "queue disabled missing demo__erase"
			}
			AddTool(s, &mcp.Tool{Name: "demo__" + spec.name, Description: spec.desc}, func(context.Context, *mcp.CallToolRequest, compactID) (*mcp.CallToolResult, any, error) {
				return nil, nil, fmt.Errorf("unexpected operation execution")
			}, "demo", labels)
		}
		for _, name := range []string{"queue", "disabled", "docs"} {
			labels := map[string]string{"capability": "read"}
			if name == "disabled" {
				labels["capability"] = "write"
			}
			AddTool(s, &mcp.Tool{Name: name}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
				var ops []CompactOperation
				for _, id := range []string{"client.resources.nodes", "res.erase", "client.resources.erase", "missing"} {
					if op, ok := LookupCompactOperation(ctx, "demo__help", id); ok {
						ops = append(ops, op)
					}
				}
				return nil, map[string]any{"links": ops}, nil
			}, "other", labels)
		}
	})
	srv := mountAll(t, r)
	if _, ok := LookupCompactOperation(t.Context(), "demo__help", "res.nodes"); ok {
		t.Fatal("leaked catalog outside request")
	}
	e := r.compact.entries["demo__help"]
	for _, tc := range []struct{ token, name string }{{"t-ro", "readonly-agent"}, {"t-filter", "filtered"}} {
		rule := r.az.ruleOf(tc.name)
		help := func(raw string) map[string]any {
			t.Helper()
			res := e.discover(rule, json.RawMessage(raw))
			if res.IsError {
				t.Fatal(raw, res)
			}
			var out map[string]any
			if err := json.Unmarshal([]byte(res.Content[0].(*mcp.TextContent).Text), &out); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(fmt.Sprint(out), "erase") {
				t.Fatal("hidden operation leaked", out)
			}
			return out
		}
		if out := help("{}"); out["total"] != float64(2) {
			t.Fatal(out)
		}
		for _, arg := range []string{`{"list_all":true,"service":"res"}`, `{"list_all":true,"query":"abc"}`, `{"list_all":true,"operation":"res.nodes"}`, `{"query":"` + strings.Repeat("长", 257) + `"}`} {
			if !e.discover(rule, json.RawMessage(arg)).IsError {
				t.Fatalf("accepted invalid options %s", arg)
			}
		}
		for i := 0; i < 3; i++ {
			out := help(fmt.Sprintf(`{"list_all":true,"limit":1,"offset":%d}`, i))
			if out["total"] != float64(2) || len(out["operations"].([]any)) != min(1, 2-i) || (out["next_offset"] != nil) != (i == 0) || out["hint"] != nil {
				t.Fatal(out)
			}
		}
		for _, q := range []string{"如何查看工作节点负载？", "排队 pending 无关词", "工作节点（pending）", "PENDING how about this"} {
			got := help(fmt.Sprintf(`{"query":%q,"detail":"auto"}`, q))
			if got["match_mode"] != "relaxed" || got["total"] != float64(1) || got["params_schema"] != nil || got["hint"] == nil {
				t.Fatal(q, got)
			}
			item := got["operations"].([]any)[0].(map[string]any)
			if item["operation"] != "res.nodes" || len(item["matched_terms"].([]any)) == 0 {
				t.Fatal(q, item)
			}
			if (tc.token == "t-ro" && fmt.Sprint(got["related_tools"]) != "[queue]") || (tc.token == "t-filter" && got["related_tools"] != nil) {
				t.Fatal(got)
			}
		}
		got := help(`{"query":"client.resources.nodes(id=123)","detail":"auto"}`)
		if got["match_mode"] != "strict" || got["params_schema"] == nil || strings.Contains(fmt.Sprint(got), "123") {
			t.Fatal(got)
		}
		for _, raw := range []string{`{"query":"client.resources.erase"}`, `{"query":"?!xyzzy"}`, `{"query":"排队","service":"elsewhere"}`} {
			got := help(raw)
			if got["total"] != float64(0) || got["match_mode"] != "none" || got["hint"] == nil {
				t.Fatal(raw, got)
			}
		}
		_, resp := postMCP(t, srv.URL, tc.token, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"docs","arguments":{}}}`)
		if strings.Contains(resp, "erase") || !strings.Contains(resp, "res.nodes") {
			t.Fatal(resp)
		}
	}
}

func TestCompactRelaxedOptIn(t *testing.T) {
	r := compactFixture(t, "capability=read")
	rule := mustAuthz(t, []string{""}, nil).ruleOf("ro")
	res := r.compact.entries["help"].discover(rule, json.RawMessage(`{"query":"alpha unknown"}`))
	if s := res.Content[0].(*mcp.TextContent).Text; !strings.Contains(s, `"operations":[]`) {
		t.Fatal(s)
	}
}
