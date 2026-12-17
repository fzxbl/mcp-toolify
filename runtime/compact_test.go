package runtime

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func compactFixture(t *testing.T, match string) *Registry {
	t.Helper()
	ResetToolsForTest()
	t.Cleanup(ResetToolsForTest)
	group := CompactGroup{Package: "demo", Group: "api", Help: "help", Routes: []CompactRoute{{Name: "run", Match: match}}}
	type input struct {
		ID int64 `json:"id"`
	}
	r := New(Config{Compact: []CompactGroup{group}}, func(s *mcp.Server, _ RegisterOptions) {
		for _, name := range []string{"alpha", "beta"} {
			AddTool(s, &mcp.Tool{Name: name, Description: "query " + name}, func(context.Context, *mcp.CallToolRequest, input) (*mcp.CallToolResult, any, error) {
				return nil, nil, nil
			}, "demo", map[string]string{"group": "api", "operation": "service." + name, "capability": "read"})
		}
	})
	t.Cleanup(func() { r.RunStop(context.Background()) })
	return r
}

func TestCompactMemberAuth(t *testing.T) {
	r := compactFixture(t, "capability=read")
	if r.err != nil {
		t.Fatal(r.err)
	}
	cat := r.compact
	for _, tc := range []struct {
		allow   string
		deny    []string
		visible bool
	}{{"name=alpha", nil, true}, {"", []string{"name=beta"}, true}, {"name=run", nil, false}, {"", []string{"name=run"}, false}} {
		az := mustAuthz(t, []string{tc.allow}, tc.deny)
		rule := az.ruleOf("ro")
		for _, name := range []string{"run", "help", "alpha", "beta"} {
			if cat.visible(rule, &mcp.Tool{Name: name}) != (tc.visible && (name == "run" || name == "help")) {
				t.Fatal(name, tc)
			}
		}
		res := cat.entries["help"].discover(rule, json.RawMessage(`{"service":"service"}`))
		text := res.Content[0].(*mcp.TextContent).Text
		if strings.Contains(text, "beta") || strings.Contains(text, "alpha") != tc.visible {
			t.Fatal(text, tc)
		}
		for _, name := range []string{"run", "alpha"} {
			for _, args := range []string{`{"operation":"service.alpha","params":{"id":9007199254740993}}`, `{"operation":"service.beta","params":{"id":1}}`, `{"operation":"service.alpha","params":{}}`, `{"operation":"service.alpha","params":{"id":"1"}}`} {
				passed := false
				call := &Call{Method: methodToolsCall, Tool: name, Args: json.RawMessage(args), Subject: &Subject{Token: "ro"}}
				result, err := az.middleware(cat)(func(_ context.Context, c *Call) (*Result, error) {
					passed = true
					if c.Tool != "alpha" || c.Labels["name"] != "alpha" || c.Meta["compact.entry"] != "run" || string(c.Args) != `{"id":9007199254740993}` {
						t.Fatalf("%+v", c)
					}
					return TextResult("ok"), nil
				})(t.Context(), call)
				want := tc.visible && name == "run" && strings.Contains(args, "9007")
				if err != nil || result.Tool.IsError == want || passed != want {
					t.Fatal(tc, name, args, result, err)
				}
			}
		}
	}
}
func TestCompactMissingRoute(t *testing.T) {
	if compactFixture(t, "risk=unknown").err == nil {
		t.Fatal("accepted member with no route")
	}
}
