package confirm

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/fzxbl/mcp-toolify/runtime"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// allowSection 造一个启用白名单的配置：ids 写进 CF_ALLOW，mutate 可再改配置。
func allowSection(t *testing.T, ids string, mutate func(*Section)) Section {
	t.Helper()
	t.Setenv("CF_ALLOW", ids)
	s := validSection(t)
	s.AllowRequestersEnv = "CF_ALLOW"
	if mutate != nil {
		mutate(&s)
	}
	return mustNormalize(t, s)
}

func resultText(t *testing.T, res *runtime.Result) string {
	t.Helper()
	if res == nil || res.Tool == nil || len(res.Tool.Content) == 0 {
		t.Fatalf("no content: %+v", res)
	}
	tc, ok := res.Tool.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content %T", res.Tool.Content[0])
	}
	return tc.Text
}

func withSubject(c *runtime.Call, id string) *runtime.Call {
	c.Subject = &runtime.Subject{ID: id}
	return c
}

const allowlistDenyMsg = "需人工确认，但发起人不在确认白名单中"

func assertAllowlistDenied(t *testing.T, res *runtime.Result, err error, next int, f *fakeConfirmer, evs []confirmEvent) {
	t.Helper()
	if err != nil || next != 0 || f.calls != 0 || !res.Tool.IsError {
		t.Fatalf("err=%v next=%d confirm=%d res=%+v", err, next, f.calls, res)
	}
	if got := resultText(t, res); !strings.Contains(got, allowlistDenyMsg) {
		t.Fatalf("text=%q", got)
	}
	if len(evs) != 1 || evs[0].Decision != "denied" || evs[0].EnforcedBy != "allowlist" {
		t.Fatalf("events %+v", evs)
	}
}

func TestAllowlistOutsiderDenied(t *testing.T) {
	sec := allowSection(t, "ou_boss", nil)
	f := &fakeConfirmer{d: Decision{Approved: true, Kind: "approved"}}
	res, err, next, evs := runMWWith(t, sec, f, hot("ou_req"), nil)
	assertAllowlistDenied(t, res, err, next, f, evs)
	ev := evs[0]
	if ev.Requester != "ou_req" || ev.MatchedSelector != "risk=high" || ev.Reason != "命中规则 risk=high" {
		t.Fatalf("event %+v", ev)
	}
}

func TestAllowlistEmptyDeniesEveryone(t *testing.T) {
	sec := allowSection(t, "", nil)
	f := &fakeConfirmer{d: Decision{Approved: true, Kind: "approved"}}
	res, err, next, evs := runMWWith(t, sec, f, hot("ou_boss"), nil)
	assertAllowlistDenied(t, res, err, next, f, evs)
}

func TestAllowlistMemberApproved(t *testing.T) {
	sec := allowSection(t, "ou_req", nil)
	f := &fakeConfirmer{d: Decision{Approved: true, Kind: "approved"}}
	res, err, next, evs := runMWWith(t, sec, f, hot("ou_req"), nil)
	if err != nil || next != 1 || f.calls != 1 || res.Tool.IsError {
		t.Fatalf("err=%v next=%d confirm=%d", err, next, f.calls)
	}
	if len(evs) != 1 || evs[0].Decision != "approved" || !evs[0].Executed {
		t.Fatalf("events %+v", evs)
	}
}

func TestAllowlistMemberStillNeedsApproval(t *testing.T) {
	sec := allowSection(t, "ou_req", nil)
	f := &fakeConfirmer{d: Decision{Approved: false, Kind: "rejected"}}
	res, err, next, evs := runMWWith(t, sec, f, hot("ou_req"), nil)
	if err != nil || next != 0 || f.calls != 1 || !res.Tool.IsError {
		t.Fatalf("err=%v next=%d confirm=%d", err, next, f.calls)
	}
	if len(evs) != 1 || evs[0].EnforcedBy == "allowlist" {
		t.Fatalf("events %+v", evs)
	}
}

func TestAllowlistNoIdentityKeepsOldMessage(t *testing.T) {
	sec := allowSection(t, "ou_boss", nil)
	f := &fakeConfirmer{d: Decision{Approved: true, Kind: "approved"}}
	res, err, next, evs := runMWWith(t, sec, f, hot(""), nil)
	if err != nil || next != 0 || f.calls != 0 {
		t.Fatalf("err=%v next=%d confirm=%d", err, next, f.calls)
	}
	if got := resultText(t, res); !strings.Contains(got, "无法确定发起人身份") {
		t.Fatalf("text=%q", got)
	}
	if len(evs) != 1 || evs[0].Decision != "rejected" || evs[0].EnforcedBy == "allowlist" {
		t.Fatalf("events %+v", evs)
	}
}

func TestAllowlistAppliesToOnErrorConfirm(t *testing.T) {
	ResetProjectorsForTest()
	t.Cleanup(ResetProjectorsForTest)
	RegisterProjector("x.del", func(json.RawMessage) map[string]string { panic("boom") })
	sec := allowSection(t, "ou_boss", func(s *Section) {
		s.Rule = []Rule{{Action: ActionConfirm, When: "x", Reason: "占位"}}
	})
	f := &fakeConfirmer{d: Decision{Approved: true, Kind: "approved"}}
	res, err, next, evs := runMWWith(t, sec, f, hot("ou_req"), nil)
	assertAllowlistDenied(t, res, err, next, f, evs)
	if !strings.HasPrefix(evs[0].Reason, "判定失败: ") {
		t.Fatalf("reason=%q", evs[0].Reason)
	}
}

func TestAllowlistIgnoredOnPassAndDeny(t *testing.T) {
	sec := allowSection(t, "ou_boss", func(s *Section) {
		s.Rule = []Rule{{Action: ActionDeny, When: "op=drop", Reason: "禁止 drop"}}
	})

	f := &fakeConfirmer{d: Decision{Approved: true, Kind: "approved"}}
	_, err, next, evs := runMWWith(t, sec, f, withSubject(callWith("x.get", map[string]string{"risk": "low"}), "ou_req"), nil)
	if err != nil || next != 1 || f.calls != 0 || len(evs) != 0 {
		t.Fatalf("pass: err=%v next=%d confirm=%d ev=%d", err, next, f.calls, len(evs))
	}

	f = &fakeConfirmer{d: Decision{Approved: true, Kind: "approved"}}
	res, err, next, evs := runMWWith(t, sec, f, withSubject(callWith("x.drop", map[string]string{"op": "drop"}), "ou_boss"), nil)
	if err != nil || next != 0 || f.calls != 0 || !res.Tool.IsError {
		t.Fatalf("deny: err=%v next=%d confirm=%d", err, next, f.calls)
	}
	if len(evs) != 1 || evs[0].EnforcedBy != "config:rule[1]" {
		t.Fatalf("events %+v", evs)
	}
}

func TestAllowlistLogValue(t *testing.T) {
	if got := allowlistLogValue(nil); got != "off" {
		t.Fatalf("nil: %q", got)
	}
	if got := allowlistLogValue(map[string]struct{}{}); got != "0" {
		t.Fatalf("empty: %q", got)
	}
	if got := allowlistLogValue(map[string]struct{}{"a": {}, "b": {}}); got != "2" {
		t.Fatalf("two: %q", got)
	}
}

func installWithLog(t *testing.T, extra string) *captureLogger {
	t.Helper()
	t.Setenv("CF_SECRET", "s")
	t.Setenv("CF_KEY", "k")
	rec := &captureLogger{}
	path := newTestConfigPath(t, installBase+`
[confirm]
confirm = ["risk=high"]
app_id = "cli_x"
app_secret_env = "CF_SECRET"
card_encrypt_key_env = "CF_KEY"
`+extra)
	r := runtime.New(runtime.Config{ConfigPath: path, Logger: rec}, nil)
	if err := Install(r); err != nil {
		t.Fatalf("Install: %v", err)
	}
	return rec
}

func TestInstallLogsAllowlistOff(t *testing.T) {
	rec := installWithLog(t, "")
	if !rec.findLine("身份为空将一律拒绝", "allowlist=off") || rec.find("白名单为空") {
		t.Fatalf("logs: %v", rec.msgs)
	}
}

func TestInstallLogsAllowlistCount(t *testing.T) {
	t.Setenv("CF_ALLOW", "ou_a,ou_b")
	rec := installWithLog(t, `allow_requesters_env = "CF_ALLOW"`+"\n")
	if !rec.findLine("身份为空将一律拒绝", "allowlist=2") || rec.find("白名单为空") {
		t.Fatalf("logs: %v", rec.msgs)
	}
	for _, m := range rec.msgs {
		if strings.Contains(m, "ou_a") {
			t.Fatalf("log leaks id: %q", m)
		}
	}
}

func TestInstallWarnsEmptyAllowlist(t *testing.T) {
	t.Setenv("CF_ALLOW", "")
	rec := installWithLog(t, `allow_requesters_env = "CF_ALLOW"`+"\n")
	if !rec.findLine("身份为空将一律拒绝", "allowlist=0") || !rec.find("确认白名单为空") {
		t.Fatalf("logs: %v", rec.msgs)
	}
}
