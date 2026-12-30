package confirm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/fzxbl/mcp-toolify/runtime"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestRequestAuthorization(t *testing.T) {
	runtime.ResetToolsForTest()
	t.Cleanup(runtime.ResetToolsForTest)
	ResetProjectorsForTest()
	t.Cleanup(ResetProjectorsForTest)
	t.Setenv("TEST_ALLOWED", "alice,bob")
	path := filepath.Join(t.TempDir(), "mcp.toml")
	if err := os.WriteFile(path, []byte(`
meta_identity_key="identity_id"
[[tokens]]
name="agent"
token="test"
applicant="test"
trust_meta_identity=true
allow=[""]
[confirm]
confirm=["capability=write"]
allow_requesters_env="TEST_ALLOWED"
[[confirm.rule]]
when="name=forbidden"
action="deny"
reason="forbidden"
`), 0600); err != nil {
		t.Fatal(err)
	}
	r := runtime.NewRegistry(runtime.Config{ConfigPath: path})
	defer r.RunStop(context.Background())
	if err := Install(r); err != nil {
		t.Fatal(err)
	}
	var executed atomic.Int32
	for _, name := range []string{"scale", "notify", "delete", "forbidden", "broken"} {
		runtime.AddTool(r.Server(), &mcp.Tool{Name: name}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			executed.Add(1)
			return nil, "ok", nil
		}, "test", map[string]string{"capability": "write"})
	}
	RegisterProjector("broken", func(json.RawMessage) Projection { return Projection{} })
	h, _, err := r.Handlers()
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(h)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	// Each invocation opens a new session, just like a direct call or a scheduled run.
	call := func(id, tool, args, choice string, wantError bool, wantPrompts int) {
		t.Helper()
		var prompts atomic.Int32
		opts := &mcp.ClientOptions{ElicitationHandler: func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			prompts.Add(1)
			if req.Params.Mode != "form" {
				t.Error("expected MCP form")
			}
			if tool == runtime.AuthorizationTool && strings.Contains(args, "notify") {
				for _, s := range []string{"scale — 扩容", "notify — 通知负责人"} {
					if !strings.Contains(req.Params.Message, s) {
						t.Error(req.Params.Message)
					}
				}
			}
			if choice == "decline" || choice == "cancel" {
				return &mcp.ElicitResult{Action: choice}, nil
			}
			content := map[string]any{"authorization_period": choice}
			if hours, err := strconv.ParseFloat(choice, 64); err == nil {
				content = map[string]any{"authorization_hours": hours}
			}
			if tool == runtime.AuthorizationTool && strings.Contains(req.Params.Message, "可以只授权部分工具") != strings.Contains(args, "\"global\"") {
				t.Errorf("unexpected scope hint: %s", req.Params.Message)
			}
			if choice == "boolean" {
				content = map[string]any{"approve": true}
			}
			return &mcp.ElicitResult{Action: "accept", Content: content}, nil
		}}
		client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, opts)
		session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL, HTTPClient: &http.Client{Transport: bearerRT{"test"}}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer session.Close()
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: json.RawMessage(args), Meta: mcp.Meta{"identity_id": id, "authorization_period": "授权 1 个月"}})
		if err != nil {
			t.Fatal(err)
		}
		if res.IsError != wantError || int(prompts.Load()) != wantPrompts {
			t.Fatalf("%s %s %s %s: prompts=%d error=%v result=%+v", id, tool, args, choice, prompts.Load(), res.IsError, res.Content)
		}
	}
	const tools = `{"scope":"tools","tools":[{"name":"scale","purpose":"扩容"},{"name":"notify","purpose":"通知负责人"}]}`
	const all = `{"scope":"global"}`
	for _, id := range []string{"", "outsider"} {
		call(id, runtime.AuthorizationTool, tools, "168", true, 0)
	}
	for _, args := range []string{`{}`, `{"scope":"tools"}`, `{"scope":"global","tools":[{"name":"scale","purpose":"扩容"}]}`,
		`{"scope":"tools","tools":[{"name":"unknown","purpose":"test"}]}`, `{"scope":"tools","tools":[{"name":"request_authorization","purpose":"test"}]}`} {
		call("alice", runtime.AuthorizationTool, args, "168", true, 0)
	}
	for _, bad := range []string{"decline", "cancel", "boolean", "授权 1 年", "0", "-1", "1.5", "745", "确认撤销"} {
		call("alice", runtime.AuthorizationTool, all, bad, true, 1)
	}
	call("alice", "scale", "{}", "decline", true, 1)
	for _, hours := range []string{"1", "6", "12", "24", "72", "168"} {
		call("alice", runtime.AuthorizationTool, tools, hours, false, 1)
	}
	call("alice", runtime.AuthorizationTool, all, "0", true, 1)
	call("alice", runtime.AuthorizationTool, `{"scope":"revoke"}`, "12", true, 1)
	if executed.Load() != 0 {
		t.Fatal("authorization ran a business tool")
	}
	call("alice", "scale", "{}", "decline", false, 0)
	call("alice", "notify", "{}", "decline", false, 0)
	call("alice", "delete", "{}", "decline", true, 1)
	call("bob", "scale", "{}", "decline", true, 1)
	call("alice", runtime.AuthorizationTool, all, "9", false, 1)
	call("alice", "delete", "{}", "decline", false, 0)
	call("alice", "forbidden", "{}", "decline", true, 0)
	call("alice", "broken", "{}", "decline", true, 1)
	call("alice", runtime.AuthorizationTool, tools, "24", false, 1)
	call("alice", "delete", "{}", "decline", true, 1)
	call("alice", runtime.AuthorizationTool, `{"scope":"revoke"}`, "确认撤销", false, 1)
	call("alice", "scale", "{}", "decline", true, 1)
	if executed.Load() != 3 {
		t.Fatal(executed.Load())
	}
}

func TestSharedAuthorization(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	replica := func() *runtime.Authorizations {
		reg := runtime.NewRegistry(runtime.Config{})
		t.Cleanup(func() { reg.RunStop(context.Background()) })
		sec := mwSection(t)
		sec.AuthorizationDir = dir
		if err := sec.registerAuthorization(reg); err != nil {
			t.Fatal(err)
		}
		return sec.authorizations
	}
	a, b := replica(), replica()
	ctx := t.Context()
	raw := []byte("test")
	if err := a.Save(ctx, "key", raw, time.Hour); err != nil {
		t.Fatal(err)
	}
	if out, err := b.Load(ctx, "key"); err != nil || string(out) != "test" {
		t.Fatal("shared grant", err)
	}
	if err := b.Save(ctx, "key", nil, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Load(ctx, "key"); !os.IsNotExist(err) {
		t.Fatal("revocation", err)
	}
}

func TestRedisAuthorization(t *testing.T) {
	db := miniredis.RunT(t)
	db.RequireUserAuth("service", "secret")
	t.Setenv("MCP_AUTHORIZATION_REDIS_ADDR", db.Addr())
	t.Setenv("MCP_AUTHORIZATION_REDIS_USERNAME", "service")
	t.Setenv("MCP_AUTHORIZATION_REDIS_PASSWORD", "secret")
	replica := func(prefix string) *runtime.Authorizations {
		t.Setenv("MCP_AUTHORIZATION_REDIS_PREFIX", prefix)
		reg := runtime.NewRegistry(runtime.Config{})
		t.Cleanup(func() { reg.RunStop(context.Background()) })
		sec := mwSection(t)
		if err := sec.registerAuthorization(reg); err != nil {
			t.Fatal(err)
		}
		return sec.authorizations
	}
	a, b, other := replica("tools:"), replica("tools:"), replica("other:")
	ctx := t.Context()
	for _, revoke := range []bool{true, false} {
		if err := a.Save(ctx, "key", []byte("grant"), time.Hour); err != nil {
			t.Fatal(err)
		}
		if data, err := b.Load(ctx, "key"); err != nil || string(data) != "grant" {
			t.Fatal("shared grant", err)
		}
		if _, err := other.Load(ctx, "key"); err == nil {
			t.Fatal("grant leaked across services")
		}
		if revoke {
			if err := b.Save(ctx, "key", nil, 0); err != nil {
				t.Fatal(err)
			}
		} else {
			db.FastForward(time.Hour)
		}
		if _, err := a.Load(ctx, "key"); err == nil {
			t.Fatal("inactive grant still present")
		}
	}
}
