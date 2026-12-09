package confirm

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/fzxbl/mcp-toolify/runtime"
)

func TestFactsOverrideStaticLabels(t *testing.T) {
	ResetProjectorsForTest()
	t.Cleanup(ResetProjectorsForTest)
	RegisterProjector("x.del", func(json.RawMessage) Projection {
		return Projection{Labels: map[string]string{"k8s.level": "read", "capability": "read"}}
	})
	c := callWith("x.del", map[string]string{"capability": "write"})
	c.Args = []byte(`{"a":1}`)
	got, _, err := runtimeLabels(c)
	if err != nil || got["capability"] != "read" || got["k8s.level"] != "read" {
		t.Fatalf("got %v %v", got, err)
	}
	// 合并结果是新表，不得写回调用自身的 labels。
	if c.Labels["capability"] != "write" || len(c.Labels) != 1 {
		t.Fatalf("call labels mutated: %v", c.Labels)
	}
}

func TestFactsWithoutProjectorCopiesLabels(t *testing.T) {
	ResetProjectorsForTest()
	t.Cleanup(ResetProjectorsForTest)
	c := callWith("x.get", map[string]string{"risk": "low"})
	got, _, err := runtimeLabels(c)
	if err != nil || got["risk"] != "low" {
		t.Fatalf("got %v %v", got, err)
	}
	got["risk"] = "high"
	if c.Labels["risk"] != "low" {
		t.Fatalf("labels aliased: %v", c.Labels)
	}
}

func TestProjectorPanicBecomesError(t *testing.T) {
	ResetProjectorsForTest()
	t.Cleanup(ResetProjectorsForTest)
	RegisterProjector("x.del", func(json.RawMessage) Projection { panic("boom") })
	_, _, err := runtimeLabels(callWith("x.del", nil))
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("want panic error, got %v", err)
	}
}

func TestProjectorNilMapBecomesError(t *testing.T) {
	ResetProjectorsForTest()
	t.Cleanup(ResetProjectorsForTest)
	RegisterProjector("x.del", func(json.RawMessage) Projection { return Projection{} })
	_, _, err := runtimeLabels(callWith("x.del", nil))
	if err == nil || !strings.Contains(err.Error(), "nil") {
		t.Fatalf("want nil-map error, got %v", err)
	}
}

func TestDenyRuleShortCircuitsWithoutCard(t *testing.T) {
	s := validSection(t)
	s.Confirm = []string{"risk=high"}
	s.Rule = []Rule{{Action: ActionDeny, When: "k8s.whitelisted=false", Reason: "白名单外"}}
	sec, err := s.normalize()
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeConfirmer{}
	call := callWith("x.del", map[string]string{"k8s.whitelisted": "false"})
	res, _, next, evs := runMWWith(t, sec, f, call, nil)
	if f.calls != 0 || next != 0 {
		t.Fatalf("confirm=%d next=%d", f.calls, next)
	}
	if res == nil || !res.Tool.IsError || call.Meta[runtime.MetaDenyReason] != "白名单外" {
		t.Fatalf("res=%+v meta=%v", res, call.Meta)
	}
	if len(evs) != 1 {
		t.Fatalf("events %+v", evs)
	}
	ev := evs[0]
	if ev.Decision != "denied" || ev.Rule == "" || ev.Reason != "白名单外" || !strings.HasPrefix(ev.EnforcedBy, "config:") || ev.Executed {
		t.Fatalf("event %+v", ev)
	}
}

func TestDenyRuleUsesProjectedFacts(t *testing.T) {
	ResetProjectorsForTest()
	t.Cleanup(ResetProjectorsForTest)
	RegisterProjector("x.del", func(json.RawMessage) Projection {
		return Projection{Labels: map[string]string{"k8s.whitelisted": "false"}}
	})
	s := validSection(t)
	s.Confirm = []string{"risk=high"}
	s.Rule = []Rule{{Action: ActionDeny, When: "k8s.whitelisted=false", Reason: "白名单外"}}
	sec, err := s.normalize()
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeConfirmer{}
	_, _, next, _ := runMWWith(t, sec, f, callWith("x.del", map[string]string{"risk": "low"}), nil)
	if f.calls != 0 || next != 0 {
		t.Fatalf("confirm=%d next=%d", f.calls, next)
	}
}

func TestProjectorFactsOverrideStaticForMatching(t *testing.T) {
	ResetProjectorsForTest()
	t.Cleanup(ResetProjectorsForTest)
	RegisterProjector("x.del", func(json.RawMessage) Projection {
		return Projection{Labels: map[string]string{"risk": "low"}}
	})
	// 静态 label 命中 risk=high，投影事实把它覆盖成 low，故不拦。
	f := &fakeConfirmer{}
	_, _, next, evs := runMWWith(t, mwSection(t), f, callWith("x.del", map[string]string{"risk": "high"}), nil)
	if f.calls != 0 || next != 1 || len(evs) != 0 {
		t.Fatalf("confirm=%d next=%d ev=%d", f.calls, next, len(evs))
	}
}

func TestProjectorPanicOnErrorDeny(t *testing.T) {
	ResetProjectorsForTest()
	t.Cleanup(ResetProjectorsForTest)
	RegisterProjector("x.del", func(json.RawMessage) Projection { panic("boom") })
	s := validSection(t)
	s.OnError = string(ActionDeny)
	sec, err := s.normalize()
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeConfirmer{}
	call := callWith("x.del", map[string]string{"risk": "high"})
	res, _, next, evs := runMWWith(t, sec, f, call, nil)
	if f.calls != 0 || next != 0 {
		t.Fatalf("confirm=%d next=%d", f.calls, next)
	}
	if res == nil || !res.Tool.IsError || call.Meta[runtime.MetaDenyReason] != "判定失败: 投影器 panic: boom" {
		t.Fatalf("res=%+v meta=%v", res, call.Meta)
	}
	if len(evs) != 1 || evs[0].Decision != "denied" || evs[0].EnforcedBy != "on_error" ||
		!strings.HasPrefix(evs[0].Reason, "判定失败: ") || evs[0].Rule != "" {
		t.Fatalf("events %+v", evs)
	}
}

func TestProjectorPanicOnErrorConfirmStillCards(t *testing.T) {
	ResetProjectorsForTest()
	t.Cleanup(ResetProjectorsForTest)
	RegisterProjector("x.del", func(json.RawMessage) Projection { panic("boom") })
	s := validSection(t)
	s.Rule = []Rule{{Action: ActionConfirm, When: "x", Reason: "占位"}}
	sec, err := s.normalize()
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeConfirmer{d: Decision{Approved: true, Kind: "approved"}}
	res, err, next, evs := runMWWith(t, sec, f, hot("ou_req"), nil)
	if err != nil || next != 1 || res.Tool.IsError {
		t.Fatalf("err=%v next=%d", err, next)
	}
	if f.calls != 1 || !strings.HasPrefix(f.op.Reason, "判定失败: ") || f.op.Rule != "" {
		t.Fatalf("confirm=%d op=%+v", f.calls, f.op)
	}
	if len(evs) != 1 || !strings.HasPrefix(evs[0].Reason, "判定失败: ") || evs[0].EnforcedBy != "on_error" {
		t.Fatalf("events %+v", evs)
	}
}

func TestProjectorNilMapOnErrorDeny(t *testing.T) {
	ResetProjectorsForTest()
	t.Cleanup(ResetProjectorsForTest)
	RegisterProjector("x.del", func(json.RawMessage) Projection { return Projection{} })
	s := validSection(t)
	s.OnError = string(ActionDeny)
	sec, err := s.normalize()
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeConfirmer{}
	res, _, next, evs := runMWWith(t, sec, f, callWith("x.del", map[string]string{"risk": "high"}), nil)
	if f.calls != 0 || next != 0 {
		t.Fatalf("confirm=%d next=%d", f.calls, next)
	}
	if res == nil || !res.Tool.IsError || len(evs) != 1 || evs[0].EnforcedBy != "on_error" {
		t.Fatalf("res=%+v events=%+v", res, evs)
	}
}

func TestProjectorNilMapOnErrorConfirmStillCards(t *testing.T) {
	ResetProjectorsForTest()
	t.Cleanup(ResetProjectorsForTest)
	RegisterProjector("x.del", func(json.RawMessage) Projection { return Projection{} })
	f := &fakeConfirmer{d: Decision{Approved: true, Kind: "approved"}}
	_, _, next, evs := runMWWith(t, mwSection(t), f, hot("ou_req"), nil)
	if next != 1 || f.calls != 1 {
		t.Fatalf("next=%d confirm=%d", next, f.calls)
	}
	if !strings.HasPrefix(f.op.Reason, "判定失败: ") || f.op.Rule != "" {
		t.Fatalf("op %+v", f.op)
	}
	if len(evs) != 1 || !strings.HasPrefix(evs[0].Reason, "判定失败: ") || evs[0].EnforcedBy != "on_error" {
		t.Fatalf("events %+v", evs)
	}
}

func TestDenyRuleWinsOverConfirmShorthand(t *testing.T) {
	s := validSection(t)
	s.Confirm = []string{"capability=write"}
	s.Rule = []Rule{{Action: ActionDeny, When: "k8s.whitelisted=false", Reason: "白名单外"}}
	sec, err := s.normalize()
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeConfirmer{d: Decision{Approved: true, Kind: "approved"}}
	call := callWith("x.del", map[string]string{"capability": "write", "k8s.whitelisted": "false"})
	res, _, next, evs := runMWWith(t, sec, f, call, nil)
	if f.calls != 0 || next != 0 {
		t.Fatalf("confirm=%d next=%d", f.calls, next)
	}
	if res == nil || !res.Tool.IsError || len(evs) != 1 || evs[0].Decision != "denied" ||
		evs[0].Rule != "k8s.whitelisted=false" {
		t.Fatalf("res=%+v events=%+v", res, evs)
	}
}

func TestConfirmRulePassesOperationAndEventFields(t *testing.T) {
	s := validSection(t)
	s.Confirm = []string{"risk=high"}
	s.Rule = []Rule{{
		Action: ActionConfirm,
		When:   "k8s.level=write",
		Reason: "写操作",
		Title:  `写 {{index . "k8s.verb"}}`,
	}}
	sec, err := s.normalize()
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeConfirmer{d: Decision{Approved: true, Kind: "approved"}}
	call := hot("ou_req")
	call.Labels = map[string]string{"k8s.level": "write", "k8s.verb": "delete"}
	_, _, next, evs := runMWWith(t, sec, f, call, nil)
	if next != 1 || f.calls != 1 {
		t.Fatalf("next=%d confirm=%d", next, f.calls)
	}
	if f.op.Rule != "k8s.level=write" || f.op.Reason != "写操作" || f.op.Title != "写 delete" {
		t.Fatalf("op %+v", f.op)
	}
	if len(evs) != 1 || evs[0].Rule != "k8s.level=write" || evs[0].Reason != "写操作" ||
		evs[0].Title != "写 delete" || !strings.HasPrefix(evs[0].EnforcedBy, "config:") {
		t.Fatalf("events %+v", evs)
	}
}

func TestConfirmWithoutTitleFallsBackEmpty(t *testing.T) {
	f := &fakeConfirmer{d: Decision{Approved: true, Kind: "approved"}}
	_, _, _, _ = runMW(t, f, hot("ou_req"), nil)
	if f.op.Title != "" || f.op.Rule != "risk=high" || f.op.Reason == "" {
		t.Fatalf("op %+v", f.op)
	}
}

// 投影器给出的 Summary 要与调用期 label 一并取出。
func TestRuntimeLabelsReturnsSummary(t *testing.T) {
	ResetProjectorsForTest()
	t.Cleanup(ResetProjectorsForTest)
	RegisterProjector("x.del", func(json.RawMessage) Projection {
		return Projection{Labels: map[string]string{"k8s.a": "1"}, Summary: "kubectl get pods"}
	})
	labels, summary, err := runtimeLabels(callWith("x.del", nil))
	if err != nil || summary != "kubectl get pods" || labels["k8s.a"] != "1" {
		t.Fatalf("labels=%v summary=%q err=%v", labels, summary, err)
	}
}

// Labels 为 nil 视为投影失败：Summary 一并丢弃，不能展示一段判定失败调用的文本。
func TestRuntimeLabelsNilLabelsDropsSummary(t *testing.T) {
	ResetProjectorsForTest()
	t.Cleanup(ResetProjectorsForTest)
	RegisterProjector("x.del", func(json.RawMessage) Projection { return Projection{Summary: "x"} })
	_, summary, err := runtimeLabels(callWith("x.del", nil))
	if err == nil || summary != "" {
		t.Fatalf("summary=%q err=%v", summary, err)
	}
}

// 命中 confirm 规则时，投影 Summary 要进 Operation，供发卡使用。
func TestConfirmRulePassesSummaryToOperation(t *testing.T) {
	ResetProjectorsForTest()
	t.Cleanup(ResetProjectorsForTest)
	RegisterProjector("x.del", func(json.RawMessage) Projection {
		return Projection{Labels: map[string]string{"k8s.level": "write"}, Summary: "kubectl get pods"}
	})
	s := validSection(t)
	s.Confirm = []string{"risk=high"}
	s.Rule = []Rule{{Action: ActionConfirm, When: "k8s.level=write", Reason: "写操作"}}
	sec, err := s.normalize()
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeConfirmer{d: Decision{Approved: true, Kind: "approved"}}
	call := hot("ou_req")
	call.Tool = "x.del"
	_, _, next, _ := runMWWith(t, sec, f, call, nil)
	if next != 1 || f.calls != 1 || f.op.Summary != "kubectl get pods" {
		t.Fatalf("next=%d confirm=%d op=%+v", next, f.calls, f.op)
	}
}
