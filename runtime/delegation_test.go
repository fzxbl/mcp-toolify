package runtime

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/fzxbl/mcp-toolify/confirmclient"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type delegationClaims = confirmclient.Claims

func argsDigest(args []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(args)) }
func TestSignedDelegation(t *testing.T) {
	secret := strings.Repeat("a", 32)
	t.Setenv("MCP_SIGN", secret)
	scope := A2AScope{Tool: "scale", Resource: "prod/pay", SkillID: "replicas.scale", Effect: "write", Bindings: map[string]string{"namespace": "pay"}}
	cfg := A2AConfig{Issuer: "1234abcd", AgentID: "agent", Service: "ops", URL: "https://ops.example.com", SecretEnv: "MCP_SIGN", Scopes: []A2AScope{scope}}
	d, err := newDelegator(cfg, strings.Repeat("b", 32))
	if err != nil {
		t.Fatal(err)
	}
	canonical := `{"a":"<>&","namespace":"pay","z":1}`
	p := delegationClaims{Iss: cfg.Issuer, Aud: "confirm", AgentID: cfg.AgentID, EntryAgentID: "entry", RootTaskID: "root", OperationID: "op", IdentityID: "alice", UserID: "alice", TenantKey: "tenant", OpenID: "ou_a", Tool: "scale", Service: "ops", Resource: scope.Resource, SkillID: scope.SkillID, Effect: "write", TaskID: "task", ArgsDigest: argsDigest([]byte(canonical)), Exp: time.Now().Add(time.Minute).Unix()}
	call := func(p delegationClaims) *Call {
		raw, _ := json.Marshal(p)
		payload := base64.RawURLEncoding.EncodeToString(raw)
		h := hmac.New(sha256.New, []byte(secret))
		h.Write([]byte(payload))
		signed := payload + "." + base64.RawURLEncoding.EncodeToString(h.Sum(nil))
		return &Call{Tool: p.Tool, Method: methodToolsCall, Labels: map[string]string{"capability": "write"}, Subject: &Subject{Token: "ops"}, Args: []byte(`{"z":1,"namespace":"pay","a":"<>&"}`), RequestMeta: mcp.Meta{delegationKey: map[string]any{"context": signed}, "identity_id": "alice"}}
	}
	for field, edit := range map[string]func(*delegationClaims){
		"issuer":   func(p *delegationClaims) { p.Iss = "other" },
		"audience": func(p *delegationClaims) { p.Aud = "other" },
		"runtime":  func(p *delegationClaims) { p.AgentID = "other" },
		"actor":    func(p *delegationClaims) { p.IdentityID = "other" },
		"expiry":   func(p *delegationClaims) { p.Exp = 0 },
		"skill":    func(p *delegationClaims) { p.SkillID = "other" },
		"effect":   func(p *delegationClaims) { p.Effect = "read" },
		"tool":     func(p *delegationClaims) { p.Tool = "other" },
		"digest":   func(p *delegationClaims) { p.ArgsDigest = "other" },
		"resource": func(p *delegationClaims) { p.Resource = "other" },
		"service":  func(p *delegationClaims) { p.Service = "other" },
	} {
		q := p
		edit(&q)
		if d.authenticate(call(q)) != nil {
			t.Errorf("accepted wrong %s", field)
		}
	}
	c := call(p)
	c.RequestMeta[delegationKey].(map[string]any)["context"] = "not.signed"
	if d.authenticate(c) != nil {
		t.Error("accepted unsigned request")
	}
	c = call(p)
	c.RequestMeta["identity_id"] = "bob"
	if d.authenticate(c) != nil {
		t.Error("spoofed identity")
	}
	for _, args := range []string{`{"namespace":"qa"}`, `{"Namespace":"qa","namespace":"pay"}`} {
		q := p
		q.ArgsDigest = argsDigest([]byte(args))
		c = call(q)
		c.Args = []byte(args)
		if d.authenticate(c) != nil {
			t.Errorf("accepted changed binding %s", args)
		}
	}
	c = call(p)
	auth := d.authenticate(c)
	if auth == nil || !auth.Matches(c) || string(c.Args) != canonical || c.Subject.ID != "alice" || c.RequestMeta[delegationKey] != nil {
		t.Fatal("valid signed request did not bind actor and arguments")
	}
	hits := 0
	run := terminus(func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		hits++
		if OperationID(ctx) != "op" || req.(*mcp.CallToolRequest).Params.Meta[delegationKey] != nil || DelegationFromContext(ctx) != nil {
			t.Error("credentials reached handler")
		}
		return &mcp.CallToolResult{}, nil
	}, methodToolsCall, &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{}})
	ctx := context.WithValue(context.Background(), delegationContext{}, auth)
	check := func(want int) {
		t.Helper()
		if _, err := run(ctx, c); err != nil || hits != want {
			t.Fatalf("hits=%d expected=%d err=%v", hits, want, err)
		}
	}
	check(0)
	auth.Permit()
	c.Args = []byte("{}")
	check(0)
	c.Args = []byte(canonical)
	check(1)
	check(1)
}

func TestA2AConfigFailClosed(t *testing.T) {
	cfg := TokenAuthzConfig{Tokens: []TokenConfig{{Token: strings.Repeat("b", 32), Name: "agent", Applicant: "ops", Allow: []string{""}, A2A: &A2AConfig{Issuer: "i", AgentID: "id", URL: "https://ops.example.com", SecretEnv: "SIGN", Service: "ops", Scopes: []A2AScope{{Tool: "get", SkillID: "read", Resource: "prod/pay", Effect: "read"}}}}}}
	t.Setenv("SIGN", "short")
	if _, err := NewTokenAuthz(cfg); err == nil {
		t.Fatal("accepted weak secret")
	}
	t.Setenv("SIGN", strings.Repeat("s", 32))
	if _, err := NewTokenAuthz(cfg); err != nil {
		t.Fatal(err)
	}
	cfg.Tokens[0].Identity = "fixed:bob"
	if _, err := NewTokenAuthz(cfg); err == nil {
		t.Fatal("accepted ambiguous identity")
	}
}

func TestDelegatedVisibilityMatchesCallPolicy(t *testing.T) {
	t.Cleanup(ResetToolsForTest)
	t.Setenv("MCP_SIGN", strings.Repeat("s", 32))
	const user = "ops"
	cfg := TokenAuthzConfig{Tokens: []TokenConfig{{Token: strings.Repeat("b", 32), Name: user, Applicant: user, Allow: []string{""}, A2A: &A2AConfig{
		Issuer: "k8s", AgentID: "id", URL: "https://ops.example.com", SecretEnv: "MCP_SIGN", Service: "ops",
		Scopes: []A2AScope{{Tool: "read", Resource: "prod", SkillID: "query", Effect: "read"}, {Tool: "scale", Resource: "prod", SkillID: "scale", Effect: "read"}},
	}}}}
	az, err := NewTokenAuthz(cfg)
	if err != nil {
		t.Fatal(err)
	}
	rule := az.ruleOf(user)
	read := &mcp.Tool{Name: "read"}
	scale := &mcp.Tool{Name: "scale"}
	other := &mcp.Tool{Name: "other"}
	entry := &mcp.Tool{Name: "entry"}
	for name, effect := range map[string]string{"read": "read", "scale": "write", "other": "read"} {
		setToolLabels(ToolInfo{Name: name, Labels: map[string]string{"capability": effect}})
		allowed, _ := checkCall(context.Background(), rule, &Call{Tool: name})
		if allowed != (name == "read") {
			t.Fatalf("unexpected decision for %s", name)
		}
	}
	all := []*mcp.Tool{read, scale, other, entry}
	got := visibleTools(context.Background(), rule, all)
	if len(got) != 1 || got[0] != read {
		t.Fatalf("unexpected tool list %v", got)
	}
	member := &compactMember{labels: map[string]string{"name": "read", "capability": "read"}, Entry: "entry"}
	cat := &compactCatalog{entries: map[string]*compactEntry{"entry": {members: []*compactMember{member}}}}
	if cat.visible(rule, entry) || !cat.visible(rule, read) || cat.visible(rule, scale) {
		t.Fatal("compact visibility differs from delegation policy")
	}
}
