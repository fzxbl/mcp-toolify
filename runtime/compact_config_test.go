package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type compactID struct {
	ID int64 `json:"id"`
}

func registerIDs(s *mcp.Server, pkg string, n int) {
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("%s__pool_op%d", pkg, i)
		labels := map[string]string{"capability": "read", "risk": "none", "service": "pool"}
		AddTool(s, &mcp.Tool{Name: name, Description: "GPU pool"}, func(_ context.Context, _ *mcp.CallToolRequest, in compactID) (*mcp.CallToolResult, any, error) {
			return ToolText(fmt.Sprint(in.ID)), nil, nil
		}, pkg, labels)
	}
}

func newCompactTestRegistry(t *testing.T, toml string, registrar Registrar) *Registry {
	t.Helper()
	ResetToolsForTest()
	t.Cleanup(ResetToolsForTest)
	r := New(Config{ConfigPath: writeTokenConfig(t, okTokenConfig+toml)}, registrar)
	t.Cleanup(func() { r.RunStop(context.Background()) })
	return r
}

func TestCompactTOML(t *testing.T) {
	r := newCompactTestRegistry(t, `
[compact]
mode = "auto"
match = "pkg in (demo,other)"
exclude = ["name=demo__pool_op5"]
min_tools = 3
page_size = 2

[[compact.groups]]
name = "special"
match = "pkg=demo,name in (demo__pool_op0,demo__pool_op1)"
exclude = ["name=demo__pool_op1"]
help = "lookup"

[[compact.groups.routes]]
name = "{group}__fetch"
match = "capability=read,!sensitive"
labels = {capability = "read", risk = "none"}
description = "Consult {help}"
`, func(s *mcp.Server, _ RegisterOptions) {
		registerIDs(s, "demo", 6)
		registerIDs(s, "other", 2)
		registerIDs(s, "ignored", 8)
	})
	srv := mountAll(t, r)
	_, list := postMCP(t, srv.URL, "t-ro", `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
	for _, name := range []string{"special__fetch", "lookup", "Consult lookup", "demo__help", "demo__read", "demo__pool_op1", "demo__pool_op5", "other__pool_op0", "ignored__pool_op0"} {
		if !strings.Contains(list, name) {
			t.Errorf("missing %s: %s", name, list)
		}
	}
	for _, name := range []string{"demo__pool_op0", "demo__pool_op2", "demo__write", "other__help", "ignored__help"} {
		if strings.Contains(list, name) {
			t.Errorf("unexpected %s: %s", name, list)
		}
	}
	help := r.compact.entries["demo__help"]
	discover := func(raw string) string {
		out := help.discover(r.az.ruleOf("readonly-agent"), json.RawMessage(raw))
		return out.Content[0].(*mcp.TextContent).Text
	}
	if s := discover(`{"service":"pool"}`); !strings.Contains(s, `"next_offset":2`) || strings.Contains(s, "pool.op4") {
		t.Fatal(s)
	}
	if s := discover(`{"service":"pool","offset":2}`); !strings.Contains(s, "pool.op4") || strings.Contains(s, "next_offset") {
		t.Fatal(s)
	}
	if s := discover(`{"query":"op4 gpu","detail":"auto"}`); !strings.Contains(s, "params_schema") || !strings.Contains(s, "pool.op4") {
		t.Fatal(s)
	}
	if s := discover(`{"query":"gpu","limit":1,"detail":"auto"}`); strings.Contains(s, "params_schema") || !strings.Contains(s, `"next_offset":1`) {
		t.Fatal(s)
	}
}

func TestCompactAutoPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, cfg string
		want      int
	}{
		{"disabled", "", 0},
		{"off", "[compact]\nmode='off'", 0},
		{"auto", "[compact]\nmode='auto'", 8},
		{"small", "[compact]\nmode='auto'\nmin_tools=9", 0},
		{"bytes", "[compact]\nmode='auto'\nmin_tools=9\nmin_schema_bytes=1", 8},
		{"explicit", "[[compact.groups]]\npackage='demo'\nmatch='risk=none'", 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newCompactTestRegistry(t, tc.cfg, func(s *mcp.Server, _ RegisterOptions) {
				registerIDs(s, "demo", 8)
				for name, labels := range map[string]map[string]string{
					"shell":     {"capability": "exec", "risk": "low"},
					"docs":      {"capability": "read", "risk": "none", "compact": "false"},
					"no_labels": {},
				} {
					AddTool(s, &mcp.Tool{Name: name}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
						return nil, nil, nil
					}, "demo", labels)
				}
			})
			if _, _, err := r.Handlers(); err != nil {
				t.Fatal(err)
			}
			got := 0
			if r.compact != nil {
				got = len(r.compact.hidden)
			}
			if got != tc.want {
				t.Fatalf("got %d, want %d", got, tc.want)
			}
		})
	}
}

func TestCompactInvalidConfig(t *testing.T) {
	for _, tc := range []struct{ name, config, reason string }{
		{"mode", "[compact]\nmode='typo'", "mode"},
		{"threshold", "[compact]\nmode='auto'\nmin_tools=-1", "threshold"},
		{"unknown", "[compact]\nmode='auto'\nmin_tool=8", "min_tool"},
		{"unknown route", "[[compact.groups]]\npackage='demo'\n[[compact.groups.routes]]\nname='read'\nmtach='risk=none'", "mtach"},
		{"selector", "[compact]\nmode='auto'\nexclude=['risk in high']", "selector"},
		{"route selector", "[[compact.groups]]\npackage='demo'\n[[compact.groups.routes]]\nname='run'\nmatch='risk in high'", "selector"},
		{"overlap", "[[compact.groups]]\npackage='demo'\n[[compact.groups]]\nname='other'\nmatch='risk=none'", "multiple"},
		{"missing route", "[[compact.groups]]\npackage='demo'\n[[compact.groups.routes]]\nname='run'\nmatch='capability=write'", "no route"},
		{"multiple routes", "[[compact.groups]]\npackage='demo'\n[[compact.groups.routes]]\nname='run'\n[[compact.groups.routes]]\nname='other'", "ambiguous"},
		{"entry", "[[compact.groups]]\npackage='demo'\nhelp='demo__pool_op0'", "duplicate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newCompactTestRegistry(t, tc.config, func(s *mcp.Server, _ RegisterOptions) { registerIDs(s, "demo", 3) })
			if _, _, err := r.Handlers(); err == nil || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("got %v, want %s", err, tc.reason)
			}
		})
	}
}

func TestCompactLateRegistration(t *testing.T) {
	for _, name := range []string{"demo__pool_op0", "demo__help", "demo__read"} {
		t.Run(name, func(t *testing.T) {
			r := newCompactTestRegistry(t, "[[compact.groups]]\npackage='demo'", func(s *mcp.Server, _ RegisterOptions) { registerIDs(s, "demo", 1) })
			r.Tool(func(s *mcp.Server) {
				AddTool(s, &mcp.Tool{Name: name}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
					return nil, nil, nil
				}, "other", nil)
			})
			if _, _, err := r.Handlers(); err == nil || !strings.Contains(err.Error(), "duplicate") {
				t.Fatal(err)
			}
		})
	}
}

func TestCompactEndToEnd(t *testing.T) {
	r := newCompactTestRegistry(t, "[[compact.groups]]\npackage='demo'\nname='z'", func(s *mcp.Server, _ RegisterOptions) { registerIDs(s, "demo", 1050) })
	var calls atomic.Int32
	r.Use(func(next Handler) Handler {
		return func(ctx context.Context, c *Call) (*Result, error) {
			if c.Method == methodToolsCall {
				calls.Add(1)
			}
			return next(ctx, c)
		}
	})
	srv := mountAll(t, r)
	_, list := postMCP(t, srv.URL, "t-ro", `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
	if !strings.Contains(list, "z__read") || strings.Contains(list, "demo__pool_op") {
		t.Fatal(list)
	}
	call := func(params string) string {
		_, s := postMCP(t, srv.URL, "t-ro", fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"z__read","arguments":{"operation":"pool.op0","params":%s}}}`, params))
		return s
	}
	for _, params := range []string{`{"id":9223372036854775808}`, `{"id":"secret"}`, `{}`, `null`} {
		if s := call(params); !strings.Contains(s, "INVALID_PARAMS") || strings.Contains(s, "permission denied") || strings.Contains(s, "secret") {
			t.Fatal(s)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("invalid request reached plugins")
	}
	if s := call(`{"id":9007199254740993}`); !strings.Contains(s, "9007199254740993") || calls.Load() != 1 {
		t.Fatal(s)
	}
}

func TestAutoCompactCrossPackage(t *testing.T) {
	r := newCompactTestRegistry(t, `
[compact]
mode = "auto"
group_by = "domain"
min_tools = 3
[[compact.routes]]
name = "{group}__query"
match = "capability in (read,inspect),risk!=high"
labels = { capability = "read", risk = "none" }
`, func(s *mcp.Server, _ RegisterOptions) {
		for i, pkg := range []string{"inventory", "quota", "billing"} {
			name := pkg + "__item_" + fmt.Sprint(i)
			AddTool(s, &mcp.Tool{Name: name}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
				return nil, nil, nil
			}, pkg,
				map[string]string{"domain": "cloud", "capability": "read", "keywords": "usage"})
		}
	})
	if _, _, err := r.Handlers(); err != nil {
		t.Fatal(err)
	}
	help := r.compact.entries["cloud__help"]
	if help == nil || len(help.byOperation) != 3 {
		t.Fatal("missing cloud group")
	}
	if m := help.byOperation["item_0"]; m == nil || m.Entry != "cloud__query" || m.labels["pkg"] != "inventory" {
		t.Fatal(m)
	}
	rule := mustAuthz(t, []string{"pkg=quota"}, nil).ruleOf("ro")
	res := help.discover(rule, []byte(`{"query":"usage"}`))
	data := res.Content[0].(*mcp.TextContent).Text
	if strings.Contains(data, "item_0") || !strings.Contains(data, "item_1") || strings.Contains(data, "item_2") {
		t.Fatal(data)
	}
}

func TestCompactOperationNames(t *testing.T) {
	for _, tc := range []struct {
		labels map[string]string
		want   string
	}{
		{nil, "alarm_rules_list"},
		{map[string]string{"service": "alarm_rules"}, "alarm_rules.list"},
		{map[string]string{"service": "alarm_rules", "operation": "alarms.all"}, "alarms.all"},
	} {
		if got := operationFor(ToolInfo{Name: "demo__alarm_rules_list", Pkg: "demo", Labels: tc.labels}); got != tc.want {
			t.Fatalf("got %s want %s", got, tc.want)
		}
	}
}

func TestCompactOwnerRouted(t *testing.T) {
	ResetOwnerRoutedForTest()
	t.Cleanup(ResetOwnerRoutedForTest)
	RegisterOwnerRouted("demo__pool_op0", "id")
	registrar := func(s *mcp.Server, _ RegisterOptions) { registerIDs(s, "demo", 9) }
	r := newCompactTestRegistry(t, "[compact]\nmode='auto'", registrar)
	if _, _, err := r.Handlers(); err != nil {
		t.Fatal(err)
	}
	if r.compact.hidden["demo__pool_op0"] || len(r.compact.hidden) != 8 {
		t.Fatal(r.compact.hidden)
	}
	explicit := newCompactTestRegistry(t, "[[compact.groups]]\npackage='demo'", registrar)
	if _, _, err := explicit.Handlers(); err == nil || !strings.Contains(err.Error(), "owner-routed") {
		t.Fatal(err)
	}
}
