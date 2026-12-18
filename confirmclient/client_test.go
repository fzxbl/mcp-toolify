package confirmclient

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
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
