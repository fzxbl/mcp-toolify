package confirm

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fzxbl/mcp-toolify/runtime"
)

type fakeConfirmer struct {
	calls int
	op    Operation
	d     Decision
	err   error
}

func (f *fakeConfirmer) Confirm(ctx context.Context, op Operation) (Decision, error) {
	f.calls++
	f.op = op
	return f.d, f.err
}

func mwSection(t *testing.T) Section {
	t.Helper()
	return validSectionNormalized(t)
}

func validSectionNormalized(t *testing.T) Section {
	s, err := validSection(t).normalize()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func runMW(t *testing.T, c Confirmer, call *runtime.Call, nextErr error) (res *runtime.Result, err error, nextCalls int, evs []confirmEvent) {
	t.Helper()
	return runMWWith(t, mwSection(t), c, call, nextErr)
}

func runMWWith(t *testing.T, sec Section, c Confirmer, call *runtime.Call, nextErr error) (res *runtime.Result, err error, nextCalls int, evs []confirmEvent) {
	t.Helper()
	mw := middleware(sec, c, func(e confirmEvent) { evs = append(evs, e) })
	h := mw(func(ctx context.Context, c *runtime.Call) (*runtime.Result, error) {
		nextCalls++
		return runtime.TextResult("ok"), nextErr
	})
	res, err = h(context.Background(), call)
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
	f := &fakeConfirmer{d: Decision{Approved: true, Kind: "approved"}}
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
	f := &fakeConfirmer{d: Decision{Approved: true, Kind: "approved", Operator: "ou_op", Token: "tok1"}}
	call := hot("ou_req")
	res, err, n, evs := runMW(t, f, call, nil)
	if err != nil || n != 1 || res.Tool.IsError {
		t.Fatalf("err=%v next=%d", err, n)
	}
	if len(evs) != 1 {
		t.Fatalf("events %d", len(evs))
	}
	e := evs[0]
	if e.Decision != "approved" || !e.Executed || e.ExecError != "" || e.Token != "tok1" || e.Operator != "ou_op" ||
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
	for _, kind := range []string{"rejected", "timeout"} {
		f := &fakeConfirmer{d: Decision{Kind: kind, Token: "t"}}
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
	// confirmer 报错（发卡失败）也必须拒绝
	f := &fakeConfirmer{d: Decision{Kind: "rejected"}, err: errors.New("send fail")}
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
	t.Setenv("CF_SECRET", "s")
	t.Setenv("CF_KEY", "k")
	r := newInstallRegistry(t, `
[confirm]
confirm = ["risk=high"]
app_id = "cli_x"
app_secret_env = "CF_SECRET"
card_encrypt_key_env = "CF_KEY"
`)
	if err := Install(r); err != nil {
		t.Fatalf("Install: %v", err)
	}
	// 未做 token 准入初始化时，需鉴权路由会被跳过；路由出现即说明它是 public。
	h, ok := r.Routes()[runtime.RoutePath(routePattern)]
	if !ok {
		t.Fatalf("callback route missing: %v", r.Routes())
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, runtime.RoutePath(routePattern), nil))
	if rec.Code == http.StatusUnauthorized {
		t.Fatal("callback route must not require bearer")
	}
	if !runtime.OwnerRoutedPathRegisteredForTest(runtime.RoutePath(routePattern)) {
		t.Fatal("owner-routed path not registered")
	}
	if len(r.Middlewares()) != 1 {
		t.Fatalf("middlewares=%d", len(r.Middlewares()))
	}
}

func TestInstallEmptySelectorFails(t *testing.T) {
	t.Setenv("CF_SECRET", "s")
	t.Setenv("CF_KEY", "k")
	r := newInstallRegistry(t, `
[confirm]
app_id = "cli_x"
app_secret_env = "CF_SECRET"
card_encrypt_key_env = "CF_KEY"
`)
	if err := Install(r); err == nil {
		t.Fatal("want error for empty selector")
	}
}

// 客户端 _meta.purpose 进发卡的 Operation 与确认审计事件。
func TestMiddlewareCarriesPurpose(t *testing.T) {
	f := &fakeConfirmer{d: Decision{Approved: true, Kind: "approved", Operator: "ou_req", Token: "tok1"}}
	call := hot("ou_req")
	call.RequestMeta = map[string]any{runtime.RequestMetaPurpose: " 清理测试命名空间 "}
	_, _, _, evs := runMW(t, f, call, nil)
	if f.op.Purpose != "清理测试命名空间" {
		t.Fatalf("op.Purpose = %q", f.op.Purpose)
	}
	if len(evs) != 1 || evs[0].Purpose != "清理测试命名空间" {
		t.Fatalf("events %+v", evs)
	}
}

func TestSeparateRecipient(t *testing.T) {
	for _, kind := range []string{"open_id", "user_id", "union_id"} {
		sec := mwSection(t)
		sec.identityType = kind
		sec.RecipientMetaKey = "feishu_{identity_type}"
		sec.allowlist = map[string]struct{}{"alice": {}}
		f := &fakeConfirmer{d: Decision{Approved: true, Kind: "approved"}}
		c := hot("alice")
		c.RequestMeta = map[string]any{"feishu_" + kind: "recipient"}
		runMWWith(t, sec, f, c, nil)
		c.TrustedMetaIdentity = true
		_, _, n, ev := runMWWith(t, sec, f, c, nil)
		if n != 1 || f.calls != 1 || f.op.Requester != "alice" || f.op.Recipient != "recipient" || ev[0].Requester != "alice" {
			t.Fatal(kind, f.op)
		}
		c.RequestMeta = nil
		runMWWith(t, sec, f, c, nil)
		if f.calls != 1 {
			t.Fatal("missing recipient accepted")
		}
	}
}
