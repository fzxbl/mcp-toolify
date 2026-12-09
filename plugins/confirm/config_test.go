package confirm

import (
	"github.com/BurntSushi/toml"
	"strings"
	"testing"
	"time"
)

func validSection(t *testing.T) Section {
	t.Helper()
	t.Setenv("CF_SECRET", "s3cret")
	t.Setenv("CF_KEY", "k3y")
	return Section{
		Confirm:           []string{"risk=high", "env in (prod)"},
		AppID:             "cli_x",
		AppSecretEnv:      "CF_SECRET",
		CardEncryptKeyEnv: "CF_KEY",
	}
}

func TestConfigNormalizeOK(t *testing.T) {
	got, err := validSection(t).normalize()
	if err != nil {
		t.Fatal(err)
	}
	if got.identityType != "open_id" || got.timeout != 300*time.Second {
		t.Fatalf("defaults: %q %v", got.identityType, got.timeout)
	}
	if got.appSecret != "s3cret" || got.encryptKey != "k3y" {
		t.Fatalf("secrets: %q %q", got.appSecret, got.encryptKey)
	}
	if got.appID != "cli_x" {
		t.Fatalf("appID: %q", got.appID)
	}
	if len(got.selectors) != 2 || len(got.selectorExprs) != 2 {
		t.Fatalf("selectors: %d %d", len(got.selectors), len(got.selectorExprs))
	}
}

func TestConfigAppIDFromEnv(t *testing.T) {
	t.Setenv("CF_APPID", "cli_env")
	s := validSection(t)
	s.AppID = ""
	s.AppIDEnv = "CF_APPID"
	got, err := s.normalize()
	if err != nil {
		t.Fatal(err)
	}
	if got.appID != "cli_env" {
		t.Fatalf("appID from env: %q", got.appID)
	}
}

func TestConfigNormalizeErrors(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Section)
		want   string
	}{
		{"empty confirm", func(s *Section) { s.Confirm = nil }, "为空"},
		{"blank selector", func(s *Section) { s.Confirm = []string{""} }, "空白"},
		{"whitespace selector", func(s *Section) { s.Confirm = []string{"risk=high", "  "} }, "空白"},
		{"bad selector", func(s *Section) { s.Confirm = []string{"risk=="} }, "selector"},
		{"bad identity", func(s *Section) { s.IdentityType = "email" }, "identity_type"},
		{"timeout zero", func(s *Section) { s.Timeout = "0" }, "timeout"},
		{"timeout negative", func(s *Section) { s.Timeout = "-5s" }, "timeout"},
		{"timeout garbage", func(s *Section) { s.Timeout = "abc" }, "timeout"},
		{"secret env unset name", func(s *Section) { s.AppSecretEnv = "CF_NOPE_UNSET" }, "app_secret_env"},
		{"secret env empty name", func(s *Section) { s.AppSecretEnv = "" }, "app_secret_env"},
		{"key env unset name", func(s *Section) { s.CardEncryptKeyEnv = "CF_NOPE_UNSET" }, "card_encrypt_key_env"},
		{"key env empty name", func(s *Section) { s.CardEncryptKeyEnv = "" }, "card_encrypt_key_env"},
		{"app_id and app_id_env both set", func(s *Section) { s.AppIDEnv = "CF_APPID" }, "二选一"},
		{"app_id and app_id_env both empty", func(s *Section) { s.AppID = ""; s.AppIDEnv = "" }, "至少配置一个"},
		{"app_id_env unset name", func(s *Section) { s.AppID = ""; s.AppIDEnv = "CF_NOPE_UNSET" }, "app_id_env"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := validSection(t)
			c.mutate(&s)
			_, err := s.normalize()
			if err == nil {
				t.Fatal("want error")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %q lacks %q", err, c.want)
			}
		})
	}
}

func TestConfigEmptyEnvValue(t *testing.T) {
	s := validSection(t)
	t.Setenv("CF_SECRET", "")
	if _, err := s.normalize(); err == nil {
		t.Fatal("empty secret value must error")
	}
	s = validSection(t)
	t.Setenv("CF_KEY", "")
	if _, err := s.normalize(); err == nil {
		t.Fatal("empty key value must error")
	}
}

func TestConfigIdentityAndTimeout(t *testing.T) {
	for _, id := range []string{"open_id", "user_id", "union_id"} {
		s := validSection(t)
		s.IdentityType = id
		got, err := s.normalize()
		if err != nil || got.identityType != id {
			t.Fatalf("%s: %v %q", id, err, got.identityType)
		}
	}
	s := validSection(t)
	s.Timeout = "90s"
	got, err := s.normalize()
	if err != nil || got.timeout != 90*time.Second {
		t.Fatalf("timeout: %v %v", err, got.timeout)
	}
}

func TestMatchConfirm(t *testing.T) {
	s, err := validSection(t).normalize()
	if err != nil {
		t.Fatal(err)
	}
	if expr, ok := matchConfirm(s, map[string]string{"risk": "high", "env": "prod"}); !ok || expr != "risk=high" {
		t.Fatalf("first match: %q %v", expr, ok)
	}
	if expr, ok := matchConfirm(s, map[string]string{"env": "prod"}); !ok || expr != "env in (prod)" {
		t.Fatalf("second match: %q %v", expr, ok)
	}
	if expr, ok := matchConfirm(s, map[string]string{"risk": "low"}); ok || expr != "" {
		t.Fatalf("miss: %q %v", expr, ok)
	}
}

func TestNormalize_NsAndForward_OK(t *testing.T) {
	s := validSection(t)
	s.Ns = "sre-mcp"
	s.Forward = []ForwardRule{
		{Ns: "vecli", Upstream: "http://127.0.0.1:8888/feishu/callback"},
		{Ns: "other", Upstream: "https://other.example.com/cb"},
	}
	got, err := s.normalize()
	if err != nil {
		t.Fatal(err)
	}
	if got.ns != "sre-mcp" {
		t.Fatalf("ns = %q", got.ns)
	}
	if got.forwards["vecli"].upstream != "http://127.0.0.1:8888/feishu/callback" || got.forwards["vecli"].mode != "raw" || len(got.forwards) != 2 {
		t.Fatalf("forwards = %v", got.forwards)
	}
}

func TestNormalize_ForwardDupNs_Err(t *testing.T) {
	s := validSection(t)
	s.Ns = "a"
	s.Forward = []ForwardRule{
		{Ns: "b", Upstream: "http://h/x"},
		{Ns: "b", Upstream: "http://h/y"},
	}
	if _, err := s.normalize(); err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("err = %v", err)
	}
}

func TestNormalize_ForwardNsEqualsSelf_Err(t *testing.T) {
	s := validSection(t)
	s.Ns = "a"
	s.Forward = []ForwardRule{{Ns: "a", Upstream: "http://h/x"}}
	if _, err := s.normalize(); err == nil || !strings.Contains(err.Error(), "自身") {
		t.Fatalf("err = %v", err)
	}
}

func TestNormalize_ForwardEmptyNs_Err(t *testing.T) {
	s := validSection(t)
	s.Forward = []ForwardRule{{Ns: " ", Upstream: "http://h/x"}}
	if _, err := s.normalize(); err == nil {
		t.Fatal("want error")
	}
}

func TestNormalize_ForwardBadUpstream_Err(t *testing.T) {
	for _, up := range []string{"", "ftp://h/x", "http://", "/just/path", "://bad"} {
		s := validSection(t)
		s.Ns = "a"
		s.Forward = []ForwardRule{{Ns: "b", Upstream: up}}
		if _, err := s.normalize(); err == nil || !strings.Contains(err.Error(), "upstream") {
			t.Fatalf("upstream %q: err = %v", up, err)
		}
	}
}

func TestNormalize_NsEmpty_LegacyOK(t *testing.T) {
	got, err := validSection(t).normalize()
	if err != nil {
		t.Fatal(err)
	}
	if got.ns != "" || len(got.forwards) != 0 {
		t.Fatalf("ns=%q forwards=%v", got.ns, got.forwards)
	}
}

func TestNormalize_ForwardDecodesFromTOML(t *testing.T) {
	t.Setenv("CF_SECRET", "s3cret")
	t.Setenv("CF_KEY", "k3y")
	src := `[confirm]
confirm = ["risk=high"]
app_id = "cli_x"
app_secret_env = "CF_SECRET"
card_encrypt_key_env = "CF_KEY"
ns = "self"

[[confirm.forward]]
ns = "vecli"
upstream = "http://ve-cli.svc:8080/confirm/callback"

[[confirm.forward]]
ns = "dsh"
upstream = "http://a.svc:3090/cb"
mode = "plaintext"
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
	if got := sec.forwards["vecli"]; got.upstream != "http://ve-cli.svc:8080/confirm/callback" {
		t.Fatalf("forwards=%v", sec.forwards)
	}
	if sec.forwards["dsh"].mode != "plaintext" {
		t.Fatalf("forwards=%v", sec.forwards)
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
	t.Setenv("CF_SECRET", "s3cret")
	t.Setenv("CF_KEY", "k3y")
	src := `[confirm]
on_error = "deny"
app_id = "cli_x"
app_secret_env = "CF_SECRET"
card_encrypt_key_env = "CF_KEY"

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
	t.Setenv("CF_SECRET", "s3cret")
	t.Setenv("CF_KEY", "k3y")
	t.Setenv("CF_ALLOW", "ou_a")
	src := `[confirm]
confirm = ["risk=high"]
app_id = "cli_x"
app_secret_env = "CF_SECRET"
card_encrypt_key_env = "CF_KEY"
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

func TestNormalize_ForwardMode(t *testing.T) {
	cases := []struct{ in, want string }{{"", "raw"}, {"raw", "raw"}, {" plaintext ", "plaintext"}}
	for _, c := range cases {
		s := validSection(t)
		s.Ns = "sre-mcp"
		s.Forward = []ForwardRule{{Ns: "dsh", Upstream: "http://a.svc:3090/feishu/card-callback", Mode: c.in}}
		got, err := s.normalize()
		if err != nil {
			t.Fatalf("mode %q: %v", c.in, err)
		}
		if got.forwards["dsh"].mode != c.want || got.forwards["dsh"].upstream != "http://a.svc:3090/feishu/card-callback" {
			t.Fatalf("mode %q: forwards=%+v", c.in, got.forwards)
		}
	}
}

func TestNormalize_ForwardBadMode_Err(t *testing.T) {
	s := validSection(t)
	s.Ns = "sre-mcp"
	s.Forward = []ForwardRule{{Ns: "dsh", Upstream: "http://a.svc:3090/cb", Mode: "clear"}}
	_, err := s.normalize()
	if err == nil || !strings.Contains(err.Error(), "dsh") || !strings.Contains(err.Error(), "clear") {
		t.Fatalf("err=%v", err)
	}
}
