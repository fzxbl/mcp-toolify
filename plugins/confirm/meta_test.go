package confirm

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/fzxbl/mcp-toolify/runtime"
)

// assertMetaMatchesEvent 断言 call.Meta 中的 confirm.* 键与 emit 出的事件逐项一致：
// 非空字段必须写入且值相同，空字段不得写入。
func assertMetaMatchesEvent(t *testing.T, call *runtime.Call, ev confirmEvent) {
	t.Helper()
	want := map[string]string{
		MetaDecision:   ev.Decision,
		MetaEnforcedBy: ev.EnforcedBy,
		MetaRule:       ev.Rule,
		MetaReason:     ev.Reason,
		MetaTitle:      ev.Title,
		MetaOperator:   ev.Operator,
		MetaToken:      ev.Token,
		MetaReplica:    ev.Replica,
	}
	for k, v := range want {
		got, ok := call.Meta[k]
		switch {
		case v == "" && ok:
			t.Errorf("%s should be absent, got %v", k, got)
		case v != "" && got != v:
			t.Errorf("%s = %v, want %q", k, got, v)
		}
	}
}

func runMeta(t *testing.T, sec Section, f *fakeConfirmer, call *runtime.Call) confirmEvent {
	t.Helper()
	_, _, _, evs := runMWWith(t, sec, f, call, nil)
	if len(evs) != 1 {
		t.Fatalf("events %+v", evs)
	}
	assertMetaMatchesEvent(t, call, evs[0])
	return evs[0]
}

func TestMetaApproved(t *testing.T) {
	call := hot("ou_req")
	f := &fakeConfirmer{d: Decision{Approved: true, Kind: "approved", Operator: "ou_req", Token: "tok1"}}
	runMeta(t, mwSection(t), f, call)
	if call.Meta[MetaDecision] != "approved" || call.Meta[MetaOperator] != "ou_req" || call.Meta[MetaToken] != "tok1" ||
		call.Meta[MetaRule] != "risk=high" || call.Meta[MetaEnforcedBy] != `config:selector "risk=high"` {
		t.Fatalf("meta %v", call.Meta)
	}
	if _, ok := call.Meta[MetaTitle]; ok {
		t.Fatalf("empty title written: %v", call.Meta)
	}
}

func TestMetaCardRejected(t *testing.T) {
	call := hot("ou_req")
	f := &fakeConfirmer{d: Decision{Approved: false, Kind: "rejected", Operator: "ou_req", Token: "tok2"}}
	runMeta(t, mwSection(t), f, call)
	if call.Meta[MetaDecision] != "rejected" || call.Meta[runtime.MetaDeniedBy] != Name {
		t.Fatalf("meta %v", call.Meta)
	}
}

func TestMetaTimeout(t *testing.T) {
	call := hot("ou_req")
	f := &fakeConfirmer{d: Decision{Approved: false, Kind: "timeout", Token: "tok3"}}
	runMeta(t, mwSection(t), f, call)
	if call.Meta[MetaDecision] != "timeout" {
		t.Fatalf("meta %v", call.Meta)
	}
	if _, ok := call.Meta[MetaOperator]; ok {
		t.Fatalf("empty operator written: %v", call.Meta)
	}
}

func TestMetaDenyRule(t *testing.T) {
	s := validSection(t)
	s.Rule = []Rule{{Action: ActionDeny, When: "risk=high", Reason: "禁止删除", Title: "删除 {{.risk}}"}}
	sec := mustNormalize(t, s)
	call := hot("ou_req")
	runMeta(t, sec, &fakeConfirmer{}, call)
	if call.Meta[MetaDecision] != "denied" || call.Meta[MetaEnforcedBy] != "config:rule[1]" ||
		call.Meta[MetaReason] != "禁止删除" || call.Meta[MetaTitle] != "删除 high" {
		t.Fatalf("meta %v", call.Meta)
	}
}

func TestMetaOnErrorDeny(t *testing.T) {
	ResetProjectorsForTest()
	t.Cleanup(ResetProjectorsForTest)
	RegisterProjector("x.del", func(json.RawMessage) map[string]string { panic("boom") })
	s := validSection(t)
	s.OnError = "deny"
	call := hot("ou_req")
	runMeta(t, mustNormalize(t, s), &fakeConfirmer{}, call)
	if call.Meta[MetaEnforcedBy] != "on_error" || !strings.HasPrefix(call.Meta[MetaReason].(string), "判定失败: ") {
		t.Fatalf("meta %v", call.Meta)
	}
}

func TestMetaAllowlistDenied(t *testing.T) {
	call := hot("ou_req")
	runMeta(t, allowSection(t, "ou_boss", nil), &fakeConfirmer{}, call)
	if call.Meta[MetaDecision] != "denied" || call.Meta[MetaEnforcedBy] != "allowlist" {
		t.Fatalf("meta %v", call.Meta)
	}
}

func TestMetaNoIdentity(t *testing.T) {
	call := hot("")
	runMeta(t, mwSection(t), &fakeConfirmer{}, call)
	if call.Meta[MetaDecision] != "rejected" {
		t.Fatalf("meta %v", call.Meta)
	}
}

func TestMetaPassThroughWritesNothing(t *testing.T) {
	call := withSubject(callWith("x.get", map[string]string{"risk": "low"}), "ou_req")
	_, _, next, evs := runMWWith(t, mwSection(t), &fakeConfirmer{}, call, nil)
	if next != 1 || len(evs) != 0 {
		t.Fatalf("next=%d ev=%d", next, len(evs))
	}
	for k := range call.Meta {
		if strings.HasPrefix(k, "confirm.") {
			t.Fatalf("pass-through wrote %s: %v", k, call.Meta)
		}
	}
}
