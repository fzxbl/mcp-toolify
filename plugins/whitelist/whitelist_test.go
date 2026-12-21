package whitelist

import (
	"context"
	"testing"

	"github.com/fzxbl/mcp-toolify/runtime"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// testSection 造一份经 normalize 的配置；tools 为空时取 ["risk=high"]。
func testSection(t *testing.T, users string, tools ...string) Section {
	t.Helper()
	if len(tools) == 0 {
		tools = []string{"risk=high"}
	}
	t.Setenv("WL_USERS", users)
	sec, err := Section{Tools: tools, UsersEnv: "WL_USERS"}.normalize()
	if err != nil {
		t.Fatal(err)
	}
	return sec
}

// run 跑一次中间件，返回结果与 next 被调用的次数。
func run(t *testing.T, sec Section, c *runtime.Call) (*runtime.Result, error, int) {
	t.Helper()
	n := 0
	next := func(context.Context, *runtime.Call) (*runtime.Result, error) {
		n++
		return &runtime.Result{Tool: &mcp.CallToolResult{}}, nil
	}
	res, err := middleware(sec, nil)(next)(context.Background(), c)
	return res, err, n
}

func hotCall(id string) *runtime.Call {
	return &runtime.Call{Method: "tools/call", Tool: "x.del",
		Labels: map[string]string{"risk": "high"}, Subject: &runtime.Subject{ID: id}}
}

func assertNoWhitelistMeta(t *testing.T, c *runtime.Call) {
	t.Helper()
	for _, k := range []string{runtime.MetaDeniedBy, runtime.MetaDenyReason, MetaDecision, MetaMatched, MetaCause} {
		if _, ok := c.Meta[k]; ok {
			t.Errorf("Meta[%q] should be absent, got %v", k, c.Meta[k])
		}
	}
}

func assertDenied(t *testing.T, c *runtime.Call, res *runtime.Result, err error, n int, reason, cause, matched string) {
	t.Helper()
	if err != nil || n != 0 {
		t.Fatalf("err=%v next=%d, want nil/0", err, n)
	}
	if res == nil || res.Tool == nil || !res.Tool.IsError {
		t.Fatalf("want IsError result, got %+v", res)
	}
	want := map[string]string{
		runtime.MetaDeniedBy:   Name,
		runtime.MetaDenyReason: reason,
		MetaDecision:           "denied",
		MetaMatched:            matched,
		MetaCause:              cause,
	}
	for k, v := range want {
		if got, _ := c.Meta[k].(string); got != v {
			t.Errorf("Meta[%q]=%q, want %q", k, got, v)
		}
	}
}

func TestMiddlewarePassThrough(t *testing.T) {
	sec := testSection(t, "ou_a")
	c := &runtime.Call{Method: "tools/list", Labels: map[string]string{"risk": "high"}}
	if _, _, n := run(t, sec, c); n != 1 {
		t.Fatalf("tools/list next=%d", n)
	}
	assertNoWhitelistMeta(t, c)
	c = &runtime.Call{Method: "tools/call", Tool: "x.get", Labels: map[string]string{"risk": "low"}}
	if _, _, n := run(t, sec, c); n != 1 {
		t.Fatalf("nomatch next=%d", n)
	}
	assertNoWhitelistMeta(t, c)
}

func TestMiddlewareAllowedWritesNothing(t *testing.T) {
	c := hotCall("ou_a")
	if _, err, n := run(t, testSection(t, "ou_a"), c); err != nil || n != 1 {
		t.Fatalf("err=%v next=%d", err, n)
	}
	assertNoWhitelistMeta(t, c)
}

func TestMiddlewareNotInList(t *testing.T) {
	c := hotCall("ou_x")
	res, err, n := run(t, testSection(t, "ou_a"), c)
	assertDenied(t, c, res, err, n, ReasonNotInList, CauseNotInList, "risk=high")
}

func TestMiddlewareNoIdentity(t *testing.T) {
	c := hotCall("")
	res, err, n := run(t, testSection(t, "ou_a"), c)
	assertDenied(t, c, res, err, n, ReasonNoIdentity, CauseNoIdentity, "risk=high")
}

func TestMiddlewareNilSubject(t *testing.T) {
	c := hotCall("")
	c.Subject = nil
	res, err, n := run(t, testSection(t, "ou_a"), c)
	assertDenied(t, c, res, err, n, ReasonNoIdentity, CauseNoIdentity, "risk=high")
}

func TestMiddlewareNilLabelsFailClosed(t *testing.T) {
	c := &runtime.Call{Method: "tools/call", Tool: "x.unknown", Subject: &runtime.Subject{ID: "ou_x"}}
	res, err, n := run(t, testSection(t, "ou_a", "risk!=low"), c)
	assertDenied(t, c, res, err, n, ReasonNotInList, CauseNotInList, "risk!=low")
}

func TestMiddlewareKeepsForeignMeta(t *testing.T) {
	sec := testSection(t, "ou_a")
	c := hotCall("ou_x")
	c.Meta = nil
	res, err, n := run(t, sec, c)
	assertDenied(t, c, res, err, n, ReasonNotInList, CauseNotInList, "risk=high")

	c = hotCall("ou_x")
	c.Meta = map[string]any{"other.k": "v"}
	run(t, sec, c)
	if c.Meta["other.k"] != "v" {
		t.Fatalf("foreign meta clobbered: %v", c.Meta)
	}
}

func TestMiddlewareEmptyListDeniesAll(t *testing.T) {
	c := hotCall("ou_a")
	res, err, n := run(t, testSection(t, ""), c)
	assertDenied(t, c, res, err, n, ReasonNotInList, CauseNotInList, "risk=high")
}

func TestGrantMatchesIdentityAndTool(t *testing.T) {
	sec := testSection(t, "full")
	grant := func(id, tool string) bool { return id == "alice" && tool == "x.del" }
	for _, tc := range []struct {
		id, tool string
		allowed  bool
	}{
		{"alice", "x.del", true}, {"alice", "x.other", false}, {"bob", "x.del", false}, {"full", "x.other", true}, {"", "x.del", false},
	} {
		c := hotCall(tc.id)
		c.Tool = tc.tool
		called := false
		h := middleware(sec, grant)(func(context.Context, *runtime.Call) (*runtime.Result, error) {
			called = true
			return runtime.TextResult("ok"), nil
		})
		_, err := h(t.Context(), c)
		if err != nil || called != tc.allowed {
			t.Errorf("%+v: err=%v called=%t", tc, err, called)
		}
	}
}
