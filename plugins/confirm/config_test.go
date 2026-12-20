package confirm

import (
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
)

func validSection(t *testing.T) Section {
	t.Helper()
	return Section{Confirm: []string{"risk=high", "env in (prod)"}}
}

func TestConfigNormalize(t *testing.T) {
	got := mustNormalize(t, validSection(t))
	if got.timeout != 300*time.Second || len(got.rules) != 2 {
		t.Fatal(got)
	}
	for _, invalid := range []Section{
		{Confirm: []string{" "}}, {Confirm: []string{"risk in"}},
		{Confirm: []string{"write"}, Timeout: "-1s"}, {Confirm: []string{"write"}, Timeout: "oops"},
	} {
		if _, err := invalid.normalize(); err == nil {
			t.Errorf("accepted %+v", invalid)
		}
	}
}

func TestRuleNormalizeRejectsBadAction(t *testing.T) {
	s := validSection(t)
	s.Rule = []Rule{{Action: "block", When: "k8s.level=write", Reason: "x"}}
	if _, err := s.normalize(); err == nil || !strings.Contains(err.Error(), "rule[1]") || !strings.Contains(err.Error(), "k8s.level=write") || !strings.Contains(err.Error(), "action") {
		t.Fatalf("want rule[1] with-when action error, got %v", err)
	}
}

func TestRuleNormalizeRequiresReason(t *testing.T) {
	s := validSection(t)
	s.Rule = []Rule{{Action: ActionDeny, When: "k8s.whitelisted=false"}}
	if _, err := s.normalize(); err == nil || !strings.Contains(err.Error(), "rule[1]") || !strings.Contains(err.Error(), "reason") {
		t.Fatalf("want rule[1] reason error, got %v", err)
	}
}

func TestRuleNormalizeBadWhen(t *testing.T) {
	s := validSection(t)
	s.Rule = []Rule{{Action: ActionConfirm, When: "k8s.level in", Reason: "x"}}
	if _, err := s.normalize(); err == nil {
		t.Fatal("want selector error")
	}
}

func TestOnErrorDefaultsToConfirmAndRejectsUnknown(t *testing.T) {
	s := validSection(t)
	got, err := s.normalize()
	if err != nil || got.onError != ActionConfirm {
		t.Fatalf("default on_error = %q, %v", got.onError, err)
	}
	s.OnError = " explode "
	if _, err := s.normalize(); err == nil {
		t.Fatal("want on_error error")
	}
	s.OnError = " deny "
	got, err = s.normalize()
	if err != nil || got.onError != ActionDeny {
		t.Fatalf("padded deny: %q %v", got.onError, err)
	}
}

func TestShorthandRulesComeAfterExplicit(t *testing.T) {
	s := validSection(t)
	s.Confirm = []string{"capability=write"}
	s.Rule = []Rule{{Action: ActionDeny, When: "k8s.whitelisted=false", Reason: "白名单外"}}
	got, err := s.normalize()
	if err != nil {
		t.Fatal(err)
	}
	if got.rules[0].action != ActionDeny || got.rules[1].raw != "capability=write" {
		t.Fatalf("order wrong: %+v", got.rules)
	}
}

func TestEmptyRuleAndConfirmFails(t *testing.T) {
	s := validSection(t)
	s.Confirm = nil
	if _, err := s.normalize(); err == nil {
		t.Fatal("want empty rules error")
	}
}

func TestMatchRulesFirstHitWins(t *testing.T) {
	s := validSection(t)
	s.Confirm = nil
	s.Rule = []Rule{
		{Action: ActionDeny, When: "k8s.whitelisted=false", Reason: "白名单外", Title: `拒绝 {{index . "k8s.level"}}`},
		{Action: ActionConfirm, When: "k8s.level=write", Reason: "写操作"},
	}
	got, err := s.normalize()
	if err != nil {
		t.Fatal(err)
	}
	labels := map[string]string{"k8s.whitelisted": "false", "k8s.level": "write"}
	r, ok := got.matchRules(labels)
	if !ok || r.action != ActionDeny {
		t.Fatalf("want first (deny), got %+v %v", r, ok)
	}
	if title := r.renderTitle(labels); title != "拒绝 write" {
		t.Fatalf("title = %q", title)
	}
	r, ok = got.matchRules(map[string]string{"k8s.level": "write"})
	if !ok || r.action != ActionConfirm || r.renderTitle(labels) != "" {
		t.Fatalf("want second (confirm, no title), got %+v %v", r, ok)
	}
	if _, ok := got.matchRules(map[string]string{"k8s.level": "read"}); ok {
		t.Fatal("want miss")
	}
}

func TestRuleTitleCompileFails(t *testing.T) {
	s := validSection(t)
	s.Rule = []Rule{{Action: ActionConfirm, When: "risk=high", Reason: "x", Title: "{{.broken"}}
	if _, err := s.normalize(); err == nil || !strings.Contains(err.Error(), "rule[1]") || !strings.Contains(err.Error(), "title") {
		t.Fatalf("want rule[1] title error, got %v", err)
	}
}

func TestNormalize_RuleDecodesFromTOML(t *testing.T) {
	src := `[confirm]
on_error = "deny"

[[confirm.rule]]
action = "deny"
when = "k8s.whitelisted=false"
reason = "白名单外"
title = "拒绝 {{.tool}}"
`
	var cfg Config
	md, err := toml.Decode(src, &cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range md.Undecoded() {
		t.Fatalf("undecoded key: %s", k)
	}
	sec, err := cfg.Confirm.normalize()
	if err != nil {
		t.Fatal(err)
	}
	if sec.onError != ActionDeny || len(sec.rules) != 1 || sec.rules[0].reason != "白名单外" || sec.rules[0].title == nil {
		t.Fatalf("decoded: onError=%q rules=%+v", sec.onError, sec.rules)
	}
}

// when 为空是有意的 catch-all：匹配任意 labels，用于兜底规则。
func TestRuleEmptyWhenIsCatchAll(t *testing.T) {
	s := validSection(t)
	s.Confirm = nil
	s.Rule = []Rule{{Action: ActionDeny, When: " ", Reason: "兜底"}}
	got, err := s.normalize()
	if err != nil {
		t.Fatal(err)
	}
	r, ok := got.matchRules(map[string]string{"anything": "x"})
	if !ok || r.action != ActionDeny {
		t.Fatalf("empty when must match any labels, got %+v %v", r, ok)
	}
	if _, ok := got.matchRules(nil); !ok {
		t.Fatal("empty when must match nil labels")
	}
}

func mustNormalize(t *testing.T, s Section) Section {
	t.Helper()
	got, err := s.normalize()
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestAllowlistOffByDefault(t *testing.T) {
	got := mustNormalize(t, validSection(t))
	if got.allowlist != nil || !got.requesterAllowed("anyone") {
		t.Fatalf("allowlist=%v", got.allowlist)
	}
}

func TestAllowlistBlankEnvNameIsOff(t *testing.T) {
	s := validSection(t)
	s.AllowRequestersEnv = "   "
	got := mustNormalize(t, s)
	if got.allowlist != nil || !got.requesterAllowed("anyone") {
		t.Fatalf("allowlist=%v", got.allowlist)
	}
}

func TestAllowlistEnvUnsetFails(t *testing.T) {
	s := validSection(t)
	s.AllowRequestersEnv = "CF_ALLOW_UNSET_NOPE"
	_, err := s.normalize()
	if err == nil || !strings.Contains(err.Error(), "allow_requesters_env") {
		t.Fatalf("err=%v", err)
	}
}

func TestAllowlistEmptyValueDeniesAll(t *testing.T) {
	for _, v := range []string{"", " ", ",", " , ,"} {
		t.Setenv("CF_ALLOW", v)
		s := validSection(t)
		s.AllowRequestersEnv = "CF_ALLOW"
		got := mustNormalize(t, s)
		if got.allowlist == nil || len(got.allowlist) != 0 || got.requesterAllowed("ou_a") {
			t.Fatalf("value %q: allowlist=%v", v, got.allowlist)
		}
	}
}

func TestAllowlistParse(t *testing.T) {
	t.Setenv("CF_ALLOW", " ou_a , ,ou_b,ou_a,")
	s := validSection(t)
	s.AllowRequestersEnv = "CF_ALLOW"
	got := mustNormalize(t, s)
	if len(got.allowlist) != 2 {
		t.Fatalf("allowlist=%v", got.allowlist)
	}
	for _, id := range []string{"ou_a", "ou_b"} {
		if !got.requesterAllowed(id) {
			t.Fatalf("%s should be allowed", id)
		}
	}
	for _, id := range []string{"ou_c", "OU_A", ""} {
		if got.requesterAllowed(id) {
			t.Fatalf("%q should not be allowed", id)
		}
	}
}

func TestAllowlistDecodesFromTOML(t *testing.T) {
	t.Setenv("CF_ALLOW", "ou_a")
	src := `[confirm]
confirm = ["risk=high"]
allow_requesters_env = "CF_ALLOW"
`
	var cfg Config
	md, err := toml.Decode(src, &cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range md.Undecoded() {
		t.Fatalf("undecoded key: %s", k)
	}
	sec := mustNormalize(t, cfg.Confirm)
	if !sec.requesterAllowed("ou_a") || sec.requesterAllowed("ou_b") {
		t.Fatalf("allowlist=%v", sec.allowlist)
	}
}
