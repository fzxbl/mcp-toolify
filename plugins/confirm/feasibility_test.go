package confirm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fzxbl/mcp-toolify/runtime"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// bearerRT 给每个请求加上 Authorization: Bearer。
type bearerRT struct{ token string }

func (b bearerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

// TestLongBlockSurvivesTransport 验证 confirm 插件的地基假设：receiving middleware
// 内长时间同步阻塞时，go-sdk + streamable-http(Stateless) 传输层不会自带更短超时，
// 也不会在阻塞期取消请求 ctx。block 取 2s，是生产 300s 的缩比。
func TestLongBlockSurvivesTransport(t *testing.T) {
	runtime.ResetToolsForTest()
	defer runtime.ResetToolsForTest()

	cfg := filepath.Join(t.TempDir(), "mcp.toml")
	body := "[[tokens]]\ntoken = \"t-ro\"\nname = \"agent\"\napplicant = \"tester\"\nallow = [\"capability=read\"]\n"
	if err := os.WriteFile(cfg, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}

	r := runtime.New(runtime.Config{ConfigPath: cfg}, func(s *mcp.Server, opts runtime.RegisterOptions) {
		runtime.AddTool(s, &mcp.Tool{Name: "demo.read", Description: "read tool"},
			func(ctx context.Context, req *mcp.CallToolRequest, in struct{}) (*mcp.CallToolResult, any, error) {
				return nil, "done", nil
			}, "demo", map[string]string{"capability": "read"})
	})
	defer r.RunStop(context.Background())

	const block = 2 * time.Second
	var ctxCanceled atomic.Bool
	var entered atomic.Bool
	r.Named("blocker")
	r.Use(func(next runtime.Handler) runtime.Handler {
		return func(ctx context.Context, c *runtime.Call) (*runtime.Result, error) {
			if c.Method != "tools/call" {
				return next(ctx, c)
			}
			entered.Store(true)
			select {
			case <-time.After(block):
			case <-ctx.Done():
				ctxCanceled.Store(true)
				return nil, ctx.Err()
			}
			return next(ctx, c)
		}
	})

	h, _, err := r.Handlers()
	if err != nil {
		t.Fatalf("Handlers: %v", err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ct := &mcp.StreamableClientTransport{
		Endpoint:   srv.URL,
		HTTPClient: &http.Client{Transport: bearerRT{"t-ro"}},
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer cs.Close()

	start := time.Now()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "demo.read", Arguments: map[string]any{}})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("CallTool: %v (elapsed %v)", err, elapsed)
	}
	if !entered.Load() {
		t.Fatal("blocking middleware never ran")
	}
	if ctxCanceled.Load() {
		t.Fatal("ctxCanceledDuringBlock = true: ctx was cancelled during the block")
	}
	if elapsed < block {
		t.Errorf("call returned after %v, before block %v", elapsed, block)
	}
	if res.IsError {
		t.Fatalf("tool result is error: %+v", res)
	}
	var got strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			got.WriteString(tc.Text)
		}
	}
	if !strings.Contains(got.String(), "done") {
		t.Errorf("result = %q, want to contain done", got.String())
	}
	t.Logf("elapsed=%v ctxCanceledDuringBlock=%v result=%q", elapsed, ctxCanceled.Load(), got.String())
}
