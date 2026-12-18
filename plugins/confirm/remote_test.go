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
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fzxbl/mcp-toolify/runtime"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestDelegatedConfirm(t *testing.T) {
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
	for _, test := range []struct {
		scenario  string
		wantClaim bool
	}{
		{"accepted", true}, {"lostclaim", true}, {"digest", true}, {"operation", true}, {"pending", true},
		{"replayed", true}, {"expired", true}, {"redirect", true}, {"no-capability", false}, {"decline", false},
		{"cancel", false}, {"false", false}, {"missing", false}, {"extra", false}, {"string", false},
	} {
		t.Run(test.scenario, func(t *testing.T) {
			runtime.ResetToolsForTest()
			t.Cleanup(runtime.ResetToolsForTest)
			var claimed, executed atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+sign("confirm-service-v1") || r.Header.Get("X-Confirm-Context") != envelope {
					t.Error("invalid credentials")
				}
				if r.Method != http.MethodPost || r.RequestURI != "/v1/confirmations/op/claim" || claimed.Swap(true) {
					t.Errorf("unexpected or repeated request %s %s", r.Method, r.RequestURI)
				}
				var body map[string]string
				if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 2 || body["operationId"] != "op" || body["digest"] != digest {
					t.Error("missing claim binding")
				}
				rec := map[string]any{"confirmationId": "cid", "operationId": "op", "digest": digest, "state": "CONFIRMED", "effect": "EXECUTE", "expiresAt": time.Now().Add(time.Minute)}
				switch test.scenario {
				case "lostclaim":
					http.Error(w, "ambiguous", 503)
					return
				case "redirect":
					http.Redirect(w, r, "/elsewhere", 307)
					return
				case "replayed":
					http.Error(w, "already claimed", 409)
					return
				case "expired":
					rec["expiresAt"] = time.Unix(0, 0)
				case "digest":
					rec["digest"] = "other"
				case "operation":
					rec["operationId"] = "other"
				case "pending":
					rec["state"] = "PENDING"
				}
				_ = json.NewEncoder(w).Encode(rec)
			}))
			defer srv.Close()
			bearer := strings.Repeat("b", 32)
			other := strings.Repeat("c", 32)
			// Exercise a mixed deployment: independent stateful stores per A2A
			// bearer, while a standalone bearer remains stateless.
			cfg := filepath.Join(t.TempDir(), "mcp.toml")
			token := func(name, value string) string {
				return fmt.Sprintf(`
[[tokens]]
token = %q
name = %q
applicant = "ops"
allow = [""]
[tokens.a2a]
issuer = "k8s"
agent_id = "uuid"
service = "ops"
url = %q
secret_env = "MCP_A2A_SECRET"
[[tokens.a2a.scopes]]
tool = "scale"
skill_id = "change"
resource = "prod"
effect = "write"
`, value, name, srv.URL)
			}
			if err := os.WriteFile(cfg, []byte(token("first", bearer)+token("second", other)+`
[[tokens]]
token = "legacy"
name = "legacy"
applicant = "ops"
allow = [""]
[confirm]
infra_only = true
confirm = ["name=other"]
`), 0600); err != nil {
				t.Fatal(err)
			}
			reg := runtime.NewRegistry(runtime.Config{ConfigPath: cfg})
			defer reg.RunStop(context.Background())
			runtime.AddTool(reg.Server(), &mcp.Tool{Name: "scale"}, func(ctx context.Context, _ *mcp.CallToolRequest, in struct {
				Count int `json:"count"`
			}) (*mcp.CallToolResult, any, error) {
				if executed.Swap(true) || !claimed.Load() || in.Count != 2 || runtime.SubjectFromContext(ctx).ID != "alice" || runtime.OperationID(ctx) != "op" {
					t.Error("unverified invocation")
				}
				return nil, "ok", nil
			}, "ops", map[string]string{"capability": "write"})
			// No selector match. Delegated writes still require confirmation.
			if err := Install(reg); err != nil {
				t.Fatal(err)
			}
			h, _, err := reg.Handlers()
			if err != nil {
				t.Fatal(err)
			}
			endpoint := httptest.NewServer(h)
			defer endpoint.Close()
			opts := &mcp.ClientOptions{}
			var asked atomic.Bool
			if test.scenario != "no-capability" {
				opts.ElicitationHandler = func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
					schema := map[string]any{"type": "object", "properties": map[string]any{"approve": map[string]any{"type": "boolean"}}, "required": []any{"approve"}}
					if asked.Swap(true) || req.Params.Mode != "form" || req.Params.Message == "" || !reflect.DeepEqual(schema, req.Params.RequestedSchema) {
						t.Error("unexpected elicitation", req.Params)
					}
					result := &mcp.ElicitResult{Action: "accept", Content: map[string]any{"approve": true}}
					switch test.scenario {
					case "decline", "cancel":
						result = &mcp.ElicitResult{Action: test.scenario}
					case "false":
						result.Content["approve"] = false
					case "string":
						result.Content["approve"] = "true"
					case "extra":
						result.Content["other"] = true
					case "missing":
						result.Content = nil
					}
					return result, nil
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, opts)
			connect := func(token string) *mcp.ClientSession {
				session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint.URL, HTTPClient: &http.Client{Transport: bearerRT{token}}}, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
				if err != nil {
					t.Fatal(err)
				}
				return session
			}
			session := connect(bearer)
			defer session.Close()
			if session.ID() == "" {
				t.Fatal("missing session")
			}
			if test.scenario == "accepted" {
				legacy := connect("legacy")
				defer legacy.Close()
				if legacy.ID() != "" {
					t.Fatal("legacy bearer now stateful")
				}
				for _, value := range []string{"", other} {
					req, err := http.NewRequestWithContext(ctx, http.MethodDelete, endpoint.URL, nil)
					if err != nil {
						t.Fatal(err)
					}
					req.Header.Set("Mcp-Session-Id", session.ID())
					if value != "" {
						req.Header.Set("Authorization", "Bearer "+value)
					}
					res, err := http.DefaultClient.Do(req)
					if err != nil {
						t.Fatal(err)
					}
					res.Body.Close()
					if res.StatusCode < 400 {
						t.Error("cross-bearer session accepted")
					}
				}
			}
			res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "scale", Arguments: json.RawMessage(args), Meta: mcp.Meta{"infra.example.com/confirm": map[string]any{"context": envelope}}})
			if err != nil {
				t.Fatal(err)
			}
			approved := test.scenario == "accepted"
			if executed.Load() != approved || res.IsError == approved || asked.Load() != (test.scenario != "no-capability") || claimed.Load() != test.wantClaim {
				t.Fatalf("executed=%t claimed=%t asked=%t result=%+v", executed.Load(), claimed.Load(), asked.Load(), res)
			}
		})
	}
}
