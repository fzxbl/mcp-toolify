package confirm

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/fzxbl/mcp-toolify/confirmclient"
	"github.com/fzxbl/mcp-toolify/runtime"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type fakeConfirmer struct {
	calls   int
	message string
	approve bool
	err     error
}

func (f *fakeConfirmer) Elicit(ctx context.Context, params *mcp.ElicitParams) (*mcp.ElicitResult, error) {
	f.calls++
	f.message = params.Message
	if f.err != nil {
		return nil, f.err
	}
	return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"approve": f.approve}}, nil
}

func mwSection(t *testing.T) Section { return mustNormalize(t, validSection(t)) }

func runMW(t *testing.T, c *fakeConfirmer, call *runtime.Call, nextErr error) (res *runtime.Result, err error, nextCalls int, evs []confirmEvent) {
	t.Helper()
	return runMWWith(t, mwSection(t), c, call, nextErr)
}

func runMWWith(t *testing.T, sec Section, c *fakeConfirmer, call *runtime.Call, nextErr error) (res *runtime.Result, err error, nextCalls int, evs []confirmEvent) {
	t.Helper()
	mw := middleware(sec, nil, func(e confirmEvent) { evs = append(evs, e) })
	h := mw(func(ctx context.Context, c *runtime.Call) (*runtime.Result, error) {
		nextCalls++
		return runtime.TextResult("ok"), nextErr
	})
	res, err = h(confirmclient.WithSession(t.Context(), c), call)
	return
}

// callWith 造一个 tools/call 调用，入参固定为 {}。
func callWith(tool string, labels map[string]string) *runtime.Call {
	return &runtime.Call{Method: "tools/call", Tool: tool, Labels: labels, Args: []byte(`{}`)}
}

func hot(subject string) *runtime.Call {
	c := &runtime.Call{Method: "tools/call", Tool: "x.del", Labels: map[string]string{"risk": "high"}, Args: []byte(`{"a":1}`)}
	if subject != "" {
		c.Subject = &runtime.Subject{ID: subject}
	}
	return c
}

func TestMiddlewarePassThrough(t *testing.T) {
	f := &fakeConfirmer{}
	c := &runtime.Call{Method: "tools/list", Labels: map[string]string{"risk": "high"}}
	_, _, n, evs := runMW(t, f, c, nil)
	if n != 1 || f.calls != 0 || len(evs) != 0 {
		t.Fatalf("list: next=%d confirm=%d ev=%d", n, f.calls, len(evs))
	}
	c = &runtime.Call{Method: "tools/call", Tool: "x.get", Labels: map[string]string{"risk": "low"}}
	_, _, n, evs = runMW(t, f, c, nil)
	if n != 1 || f.calls != 0 || len(evs) != 0 {
		t.Fatalf("nomatch: next=%d confirm=%d ev=%d", n, f.calls, len(evs))
	}
}

func TestMiddlewareNoIdentity(t *testing.T) {
	f := &fakeConfirmer{approve: true}
	res, err, n, evs := runMW(t, f, hot(""), nil)
	if err != nil || n != 0 || f.calls != 0 {
		t.Fatalf("err=%v next=%d confirm=%d", err, n, f.calls)
	}
	if !res.Tool.IsError {
		t.Fatal("want IsError")
	}
	if len(evs) != 1 || evs[0].Decision != "rejected" {
		t.Fatalf("events %+v", evs)
	}
}

func TestMiddlewareApproved(t *testing.T) {
	f := &fakeConfirmer{approve: true}
	call := hot("ou_req")
	res, err, n, evs := runMW(t, f, call, nil)
	if err != nil || n != 1 || res.Tool.IsError {
		t.Fatalf("err=%v next=%d", err, n)
	}
	if len(evs) != 1 {
		t.Fatalf("events %d", len(evs))
	}
	e := evs[0]
	if e.Decision != "approved" || !e.Executed || e.ExecError != "" || e.Token != "" || e.Operator != "ou_req" ||
		e.Requester != "ou_req" || e.Tool != "x.del" || e.MatchedSelector == "" || e.Replica != runtime.SelfHostPort() || e.ParamDigest == "" {
		t.Fatalf("event %+v", e)
	}

	boom := errors.New("boom")
	_, err, n, evs = runMW(t, f, hot("ou_req"), boom)
	if !errors.Is(err, boom) || n != 1 || !evs[0].Executed || evs[0].ExecError != "boom" {
		t.Fatalf("err=%v ev=%+v", err, evs[0])
	}
}

func TestMiddlewareDenied(t *testing.T) {
	for kind, cause := range map[string]error{"rejected": confirmclient.ErrDeclined, "timeout": context.DeadlineExceeded} {
		f := &fakeConfirmer{err: cause}
		call := hot("ou_req")
		res, err, n, evs := runMW(t, f, call, nil)
		if err != nil || n != 0 || !res.Tool.IsError {
			t.Fatalf("%s: err=%v next=%d", kind, err, n)
		}
		if call.Meta[runtime.MetaDeniedBy] != Name {
			t.Fatalf("%s: meta %v", kind, call.Meta)
		}
		if len(evs) != 1 || evs[0].Decision != kind || evs[0].Executed {
			t.Fatalf("%s: events %+v", kind, evs)
		}
	}
	// confirmer 报错（MCP 请求失败）也必须拒绝
	f := &fakeConfirmer{err: errors.New("send fail")}
	_, _, n, evs := runMW(t, f, hot("ou_req"), nil)
	if n != 0 || len(evs) != 1 || evs[0].Decision != "rejected" {
		t.Fatalf("send fail: next=%d ev=%+v", n, evs)
	}
}

const installBase = `
[[tokens]]
token = "t-ops"
name = "ops-agent"
applicant = "tester"
allow = ["capability=read"]
`

func newInstallRegistry(t *testing.T, body string) *runtime.Registry {
	t.Helper()
	return runtime.New(runtime.Config{ConfigPath: newTestConfigPath(t, installBase+body)}, nil)
}

func TestInstallOK(t *testing.T) {
	r := newInstallRegistry(t, `
[confirm]
confirm = ["risk=high"]
`)
	if err := Install(r); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if len(r.Routes()) != 0 {
		t.Fatal("confirm registered an HTTP route")
	}
	if len(r.Middlewares()) != 1 {
		t.Fatalf("middlewares=%d", len(r.Middlewares()))
	}
}

func TestInstallEmptySelectorFails(t *testing.T) {
	r := newInstallRegistry(t, `
[confirm]
`)
	if err := Install(r); err == nil {
		t.Fatal("want error for empty selector")
	}
}

// 客户端 _meta.purpose 进入确认提示的 Operation 与确认审计事件。
func TestMiddlewareCarriesPurpose(t *testing.T) {
	f := &fakeConfirmer{approve: true}
	call := hot("ou_req")
	call.RequestMeta = map[string]any{runtime.RequestMetaPurpose: " 清理测试命名空间 "}
	_, _, _, evs := runMW(t, f, call, nil)
	if !strings.Contains(f.message, "清理测试命名空间") {
		t.Fatalf("op.Purpose = %q", f.message)
	}
	if len(evs) != 1 || evs[0].Purpose != "清理测试命名空间" {
		t.Fatalf("events %+v", evs)
	}
}

func TestGrantedRequesterStillNeedsApproval(t *testing.T) {
	sec := allowSection(t, "", nil)
	grant := func(id, tool string) bool { return id == "alice" && tool == "x.del" }
	for _, tc := range []struct {
		id                  string
		approve             bool
		prompts, executions int
	}{
		{"alice", true, 1, 1}, {"alice", false, 1, 0}, {"bob", true, 0, 0}, {"", true, 0, 0},
	} {
		f := &fakeConfirmer{approve: tc.approve}
		n := 0
		h := middleware(sec, grant, func(confirmEvent) {})(func(context.Context, *runtime.Call) (*runtime.Result, error) {
			n++
			return runtime.TextResult("ok"), nil
		})
		_, err := h(confirmclient.WithSession(t.Context(), f), hot(tc.id))
		if err != nil || f.calls != tc.prompts || n != tc.executions {
			t.Errorf("%+v: err=%v prompts=%d executions=%d", tc, err, f.calls, n)
		}
	}
}
