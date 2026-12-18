package confirmclient

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestModeIsolation(t *testing.T) {
	const env = "MCP_CONFIRM_CONFIG"
	const bearer = "test-bearer-00000000000000000000"
	const secret = "test-secret-00000000000000000000"
	t.Setenv("TEST_CONFIRM_SECRET", secret)
	t.Setenv(env, "")
	if err := os.Unsetenv(env); err != nil {
		t.Fatal(err)
	}
	legacy, err := FromEnv(bearer)
	if err != nil || legacy != nil {
		t.Fatal("unexpected managed mode")
	}
	if d, err := legacy.Verify("call_api", nil, nil); d != nil || err != nil {
		t.Fatal("ordinary legacy call was rejected")
	}
	if _, err := legacy.Verify("call_api", nil, map[string]any{MetaKey: nil}); err == nil {
		t.Fatal("a delegated request must never enter the legacy confirmation path")
	}

	raw, err := json.Marshal(Config{
		Issuer: "0123abcd", AgentID: "agent", Service: "ops", URL: "https://agent.example.com", SecretEnv: "TEST_CONFIRM_SECRET",
		Scopes: []Scope{{SkillID: "ve.instances", Tool: "call_api", Resource: "ve/ecs", Effect: "write"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	valid := string(raw)
	for _, invalid := range []string{"", "null", "{}", valid + "{}", strings.Replace(valid, "issuer", "typo", 1), strings.Replace(valid, ".com", ".com/path", 1)} {
		t.Setenv(env, invalid)
		if _, err := FromEnv(bearer); err == nil {
			t.Fatalf("invalid managed setting accepted: %q", invalid)
		}
	}
	t.Setenv(env, valid)
	for _, invalid := range []string{"", "short", secret, bearer + " "} {
		if _, err := FromEnv(invalid); err == nil {
			t.Fatal("unsafe bearer accepted")
		}
	}
	client, err := FromEnv(bearer)
	if err != nil || client == nil {
		t.Fatal("expected managed mode", err)
	}
	if _, err := client.Verify("call_api", nil, map[string]any{"identity_id": "alice"}); err == nil {
		t.Fatal("unsigned metadata was trusted in managed mode")
	}
}

func TestManagedPolicyIsExplicitAndBindsPurpose(t *testing.T) {
	t.Setenv("TEST_CONFIRM_SECRET", strings.Repeat("s", 32))
	bearer := strings.Repeat("b", 32)
	wildcard := Scope{Tool: "*", SkillID: "*", Resource: "*", Effect: "managed", Bindings: map[string]string{}}
	cfg := Config{Issuer: "agent", AgentID: "uuid", Service: "ops", SecretEnv: "TEST_CONFIRM_SECRET", URL: "http://localhost:3091", Scopes: []Scope{wildcard}}
	client, err := New(cfg, bearer)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Scope{
		{Tool: "*", SkillID: "*", Resource: "*", Effect: "write"},
		{Tool: "*", SkillID: "*", Resource: "*", Effect: "managed"},
		{Tool: "read", SkillID: "*", Resource: "*", Effect: "managed", Bindings: map[string]string{}},
	} {
		cfg.Scopes = []Scope{bad}
		if _, err := New(cfg, bearer); err == nil {
			t.Fatal("accepted implicit managed policy", bad)
		}
	}
	claims := Claims{Iss: "agent", AgentID: "uuid", EntryAgentID: "root", RootTaskID: "r", TaskID: "t", OperationID: "o", Aud: "confirm", Service: "ops", Tool: "query", SkillID: "business", Resource: "account", Effect: "managed", Purpose: "查询实例", ArgsDigest: argsDigest([]byte("{}")), TenantKey: "team", SenderTenantKey: "team", IdentityID: "u", UserID: "u", OpenID: "ou_u", Exp: time.Now().Unix() + 60}
	sign := func() map[string]any {
		data, _ := json.Marshal(claims)
		raw := base64.RawURLEncoding.EncodeToString(data)
		return map[string]any{MetaKey: map[string]any{"context": raw + "." + client.signature(raw)}, "purpose": claims.Purpose}
	}
	meta := sign()
	d, err := client.Verify("query", nil, meta)
	if err != nil || !d.IsManaged() || d.IsWrite() || d.Matches("query", "u", "unknown", []byte("{}")) {
		t.Fatal("invalid managed verification", err)
	}
	meta["purpose"] = "another"
	if _, err := client.Verify("query", nil, meta); err == nil {
		t.Fatal("accepted forged purpose")
	}
	claims.Effect = "read"
	if _, err := client.Verify("query", nil, sign()); err == nil {
		t.Fatal("accepted downgraded scope")
	}
}
