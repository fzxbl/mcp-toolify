package confirm

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fzxbl/mcp-toolify/runtime"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestDelegatedConfirm(t *testing.T) {
	t.Cleanup(runtime.ResetToolsForTest)
	s := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	runtime.AddTool(s, &mcp.Tool{Name: "scale"}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
		panic("unexpected invocation")
	}, "ops", map[string]string{"capability": "write"})
	secret := strings.Repeat("a", 32)
	t.Setenv("MCP_A2A_SECRET", secret)
	sign := func(data string) string {
		h := hmac.New(sha256.New, []byte(secret))
		h.Write([]byte(data))
		return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
	}
	args := `{"count":2}`
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(args)))
	claims := fmt.Sprintf(`{"iss":"k8s","aud":"confirm","agentId":"uuid","entryAgentId":"root","rootTaskId":"r","operationId":"op","identityId":"alice","tenantKey":"tenant","openId":"ou_a","userId":"alice","tool":"scale","service":"ops","resource":"prod","skillId":"change","effect":"write","taskId":"task","argsDigest":"%s","exp":%d}`, digest, time.Now().Add(time.Minute).Unix())
	payload := base64.RawURLEncoding.EncodeToString([]byte(claims))
	envelope := payload + "." + sign(payload)
	for _, scenario := range []string{"accepted", "reconnect", "lostclaim", "declined", "digest", "actor", "timeout", "replayed", "expired", "cancel", "redirect"} {
		t.Run(scenario, func(t *testing.T) {
			var claimed, canceled, read atomic.Bool
			expires := time.Now().Add(time.Minute)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+sign("confirm-service-v1") || r.Header.Get("X-Confirm-Context") != envelope {
					t.Error("invalid credentials")
				}
				rec := map[string]any{"confirmationId": "cid", "operationId": "op", "effect": "EXECUTE", "digest": digest, "state": "CONFIRMED", "expiresAt": expires}
				switch r.Method + " " + r.RequestURI {
				case "POST /v1/confirmations":
					var body struct {
						TemplateID string
						Fields     map[string]string
					}
					if json.NewDecoder(r.Body).Decode(&body) != nil || body.TemplateID != "tool.arguments.v1" || body.Fields["tool"] != "scale" || body.Fields["arguments"] != args {
						t.Error("malformed request")
					}
					rec["state"] = "PENDING"
					if scenario == "redirect" {
						http.Redirect(w, r, "/elsewhere", 307)
						return
					}
				case "GET /v1/confirmations/cid?waitSeconds=25":
					switch scenario {
					case "reconnect":
						if !read.Swap(true) {
							http.Error(w, "disconnected", 503)
							return
						}
					case "declined":
						rec["state"] = "DECLINED"
					case "expired":
						rec["expiresAt"] = time.Unix(0, 0)
					case "digest":
						rec["digest"] = "other"
					case "timeout":
						http.Error(w, "timeout", 504)
						return
					case "actor":
						rec["operationId"] = "other"
					case "cancel":
						cancel()
					}
				case "POST /v1/confirmations/cid/claim":
					if claimed.Swap(true) {
						t.Error("claim retried")
					}
					if scenario == "lostclaim" {
						http.Error(w, "ambiguous", 503)
						return
					}
					if scenario == "replayed" {
						http.Error(w, "already claimed", 409)
						return
					}
				case "POST /v1/confirmations/cid/cancel":
					canceled.Store(true)
				default:
					t.Errorf("unexpected request %s", r.RequestURI)
				}
				_ = json.NewEncoder(w).Encode(rec)
			}))
			defer srv.Close()
			token := runtime.TokenConfig{Name: "trusted", Token: strings.Repeat("b", 32), Applicant: "ops", Allow: []string{""}, A2A: &runtime.A2AConfig{Issuer: "k8s", AgentID: "uuid", Service: "ops", URL: srv.URL, SecretEnv: "MCP_A2A_SECRET", Scopes: []runtime.A2AScope{{Tool: "scale", Resource: "prod", Effect: "write", SkillID: "change"}}}}
			az, err := runtime.NewTokenAuthz(runtime.TokenAuthzConfig{Tokens: []runtime.TokenConfig{token}})
			if err != nil {
				t.Fatal(err)
			}
			// No selector match. Delegated writes still require confirmation.
			sec, err := (Section{InfraOnly: true, Confirm: []string{"name=other"}}).normalize()
			if err != nil {
				t.Fatal(err)
			}
			executed := false
			handle := runtime.Chain([]runtime.Middleware{az.Middleware(), middleware(sec, nil, func(confirmEvent) {})}, func(ctx context.Context, c *runtime.Call) (*runtime.Result, error) {
				executed = true
				if c.Subject.ID != "alice" || runtime.SubjectFromContext(ctx) != c.Subject {
					t.Error("unverified actor")
				}
				return runtime.TextResult("ok"), nil
			})
			call := callWith("scale", map[string]string{"capability": "write"})
			call.Args = []byte(args)
			call.Subject = &runtime.Subject{Token: token.Name}
			call.RequestMeta = mcp.Meta{"infra.example.com/confirm": map[string]any{"context": envelope}}
			res, err := handle(ctx, call)
			approved := scenario == "accepted" || scenario == "reconnect"
			if err != nil || executed != approved || res.Tool.IsError == executed || canceled.Load() != (scenario == "cancel") || claimed.Load() != (approved || scenario == "replayed" || scenario == "lostclaim") {
				t.Fatalf("err=%v executed=%t claimed=%t canceled=%t", err, executed, claimed.Load(), canceled.Load())
			}
		})
	}
}
