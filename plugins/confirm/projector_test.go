package confirm

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/fzxbl/mcp-toolify/runtime"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// captureLogger 收集日志行，用于断言安装期摘要日志确实打出来了。
type captureLogger struct {
	mu   sync.Mutex
	msgs []string
}

func (l *captureLogger) Log(_ context.Context, _ slog.Level, msg string, _ ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.msgs = append(l.msgs, msg)
}

func (l *captureLogger) find(sub string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, m := range l.msgs {
		if strings.Contains(m, sub) {
			return true
		}
	}
	return false
}

// newTestRegistry 造一个能走到 build 的 registry：临时目录里的最小合法配置 +
// confirm.Install。registrar 用于预先注册工具，nil 表示一个工具都不注册。
func newTestRegistry(t *testing.T, registrar runtime.Registrar) *runtime.Registry {
	t.Helper()
	runtime.ResetToolsForTest()
	t.Cleanup(runtime.ResetToolsForTest)
	path := filepath.Join(t.TempDir(), "mcp.toml")
	body := installBase + `
[confirm]
confirm = ["risk=high"]
app_id = "cli_x"
app_secret_env = "CF_SECRET"
card_encrypt_key_env = "CF_KEY"
`
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	runtime.ResetOwnerRoutedPathsForTest()
	t.Cleanup(runtime.ResetOwnerRoutedPathsForTest)
	t.Setenv("CF_SECRET", "s")
	t.Setenv("CF_KEY", "k")
	r := runtime.New(runtime.Config{ConfigPath: path, Logger: &captureLogger{}}, registrar)
	if err := Install(r); err != nil {
		t.Fatalf("Install: %v", err)
	}
	return r
}

func withTools(names ...string) runtime.Registrar {
	return func(s *mcp.Server, _ runtime.RegisterOptions) {
		for _, name := range names {
			runtime.AddTool(s, &mcp.Tool{Name: name},
				func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
					return nil, nil, nil
				}, "demo", nil)
		}
	}
}

func TestRegisterProjectorRoundTrip(t *testing.T) {
	ResetProjectorsForTest()
	defer ResetProjectorsForTest()
	RegisterProjector("k8s.kubectl", func(json.RawMessage) map[string]string {
		return map[string]string{"k8s.level": "write"}
	})
	p, ok := LookupProjector("k8s.kubectl")
	if !ok || p(json.RawMessage(`{}`))["k8s.level"] != "write" {
		t.Fatal("projector not stored")
	}
}

func TestRegisterProjectorOverwritesSameName(t *testing.T) {
	ResetProjectorsForTest()
	defer ResetProjectorsForTest()
	RegisterProjector("k8s.kubectl", func(json.RawMessage) map[string]string {
		return map[string]string{"v": "first"}
	})
	RegisterProjector("k8s.kubectl", func(json.RawMessage) map[string]string {
		return map[string]string{"v": "second"}
	})
	p, ok := LookupProjector("k8s.kubectl")
	if !ok || p(nil)["v"] != "second" {
		t.Fatalf("同名注册应后者覆盖前者, got %v", p(nil))
	}
}

func TestLookupProjectorMissing(t *testing.T) {
	ResetProjectorsForTest()
	defer ResetProjectorsForTest()
	if _, ok := LookupProjector("nope.missing"); ok {
		t.Fatal("未注册的工具不应查到 projector")
	}
}

func TestOnBuildRejectsDanglingProjector(t *testing.T) {
	ResetProjectorsForTest()
	defer ResetProjectorsForTest()
	RegisterProjector("nope.missing", func(json.RawMessage) map[string]string { return nil })
	r := newTestRegistry(t, nil)
	_, _, err := r.Handlers()
	if !errors.Is(err, ErrDanglingProjector) {
		t.Fatalf("want ErrDanglingProjector, got %v", err)
	}
	if !strings.Contains(err.Error(), "nope.missing") {
		t.Fatalf("错误里要带悬空的工具名: %v", err)
	}
}

func TestOnBuildAcceptsRegisteredProjector(t *testing.T) {
	ResetProjectorsForTest()
	defer ResetProjectorsForTest()
	RegisterProjector("demo.read", func(json.RawMessage) map[string]string {
		return map[string]string{"k8s.level": "read"}
	})
	r := newTestRegistry(t, withTools("demo.read"))
	if _, _, err := r.Handlers(); err != nil {
		t.Fatalf("已注册工具上的 projector 不得让启动失败: %v", err)
	}
}

func TestOnBuildLogsSummary(t *testing.T) {
	ResetProjectorsForTest()
	defer ResetProjectorsForTest()
	rec := &captureLogger{}
	runtime.ResetToolsForTest()
	t.Cleanup(runtime.ResetToolsForTest)
	path := filepath.Join(t.TempDir(), "mcp.toml")
	body := installBase + `
[confirm]
rule = []
confirm = ["risk=high"]
on_error = "deny"
app_id = "cli_x"
app_secret_env = "CF_SECRET"
card_encrypt_key_env = "CF_KEY"
`
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	runtime.ResetOwnerRoutedPathsForTest()
	t.Cleanup(runtime.ResetOwnerRoutedPathsForTest)
	t.Setenv("CF_SECRET", "s")
	t.Setenv("CF_KEY", "k")
	RegisterProjector("demo.read", func(json.RawMessage) map[string]string { return nil })

	r := runtime.New(runtime.Config{ConfigPath: path, Logger: rec}, withTools("demo.read"))
	if err := Install(r); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if _, _, err := r.Handlers(); err != nil {
		t.Fatalf("Handlers: %v", err)
	}
	if !rec.find("rules=1") || !rec.find("on_error=deny") {
		t.Fatalf("OnBuild 摘要日志缺 rules/on_error: %v", rec.msgs)
	}
	if !rec.find("projectors=1") {
		t.Fatalf("Install 日志缺 projectors=1: %v", rec.msgs)
	}
}
