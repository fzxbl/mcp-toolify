package whitelist

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fzxbl/mcp-toolify/plugins/audit"
	"github.com/fzxbl/mcp-toolify/runtime"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const installBase = `
[[tokens]]
token = "t-ops"
name = "ops-agent"
applicant = "tester"
allow = ["capability=read"]
`

const installSection = `
[whitelist]
tools = ["risk=high"]
users_env = "WL_USERS"
`

type logLine struct {
	level slog.Level
	msg   string
}

type captureLogger struct {
	mu    sync.Mutex
	lines []logLine
}

func (l *captureLogger) Log(_ context.Context, level slog.Level, msg string, _ ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, logLine{level, msg})
}

func (l *captureLogger) snapshot() []logLine {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]logLine(nil), l.lines...)
}

// newTestConfigPath 写一份临时配置并重置进程级工具注册表。
func newTestConfigPath(t *testing.T, body string) string {
	t.Helper()
	runtime.ResetToolsForTest()
	t.Cleanup(runtime.ResetToolsForTest)
	path := filepath.Join(t.TempDir(), "mcp.toml")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func newRegistry(t *testing.T, body string, log runtime.Logger) *runtime.Registry {
	t.Helper()
	return runtime.New(runtime.Config{ConfigPath: newTestConfigPath(t, installBase+body), Logger: log}, nil)
}

func TestInstallOK(t *testing.T) {
	t.Setenv("WL_USERS", "ou_a,ou_b")
	log := &captureLogger{}
	r := newRegistry(t, installSection, log)
	if err := Install(r); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if n := len(r.Middlewares()); n != 1 {
		t.Fatalf("middlewares=%d, want 1", n)
	}
	found := false
	for _, l := range log.snapshot() {
		if strings.Contains(l.msg, "ou_a") || strings.Contains(l.msg, "ou_b") {
			t.Errorf("log leaks user list: %q", l.msg)
		}
		if strings.Contains(l.msg, "[mcp] whitelist:") && strings.Contains(l.msg, "risk=high") && strings.Contains(l.msg, "users=2") {
			found = true
		}
	}
	if !found {
		t.Fatalf("startup log missing, got %+v", log.snapshot())
	}
}

func TestInstallMissingSectionFails(t *testing.T) {
	r := newRegistry(t, "", &captureLogger{})
	err := Install(r)
	// 报错要提示「段缺失」，否则运维会去找一个不存在的 tools 行。
	for _, want := range []string{"[whitelist] 配置无效", "缺少 [whitelist] 段"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("err=%v, want contains %q", err, want)
		}
	}
}

func TestInstallLogsEmptyListWarning(t *testing.T) {
	for _, tc := range []struct{ name, users string }{
		{"empty string", ""},
		{"only separators", " , ,"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("WL_USERS", tc.users)
			log := &captureLogger{}
			if err := Install(newRegistry(t, installSection, log)); err != nil {
				t.Fatalf("Install: %v", err)
			}
			for _, l := range log.snapshot() {
				if l.level == slog.LevelWarn && strings.Contains(l.msg, "名单为空") {
					return
				}
			}
			t.Fatalf("want a Warn containing 名单为空, got %+v", log.snapshot())
		})
	}
}

// TestDenialReachesAudit：装在外层的 audit 必须能记下白名单拒绝的拒绝方、原因与 whitelist.* 判据。
// audit.OnEvent 是进程级注册且没有注销接口，本包只有这一个测试注册 sink。
//
// sink 用非阻塞写入：`go test -count=N` 会把本测试跑 N 遍，每遍都追加一个 sink 而旧 sink
// 的 channel 已无人读取。阻塞写会让 audit 的单 worker 在第 N 遍永久卡住。
func TestDenialReachesAudit(t *testing.T) {
	t.Setenv("WL_USERS", "ou_a")
	events := make(chan audit.Event, 8)
	audit.OnEvent(func(e audit.Event) error {
		select {
		case events <- e:
		default:
		}
		return nil
	})

	r := newRegistry(t, installSection, &captureLogger{})
	if err := audit.Install(r); err != nil {
		t.Fatalf("audit.Install: %v", err)
	}
	if err := Install(r); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if _, _, err := r.Handlers(); err != nil {
		t.Fatalf("Handlers: %v", err)
	}
	t.Cleanup(func() { r.RunStop(context.Background()) })

	final := func(context.Context, *runtime.Call) (*runtime.Result, error) {
		t.Error("downstream must not run for a denied call")
		return &runtime.Result{Tool: &mcp.CallToolResult{}}, nil
	}
	c := &runtime.Call{Method: "tools/call", Tool: "x.del",
		Labels: map[string]string{"risk": "high"}, Subject: &runtime.Subject{ID: "ou_x"}}
	if _, err := runtime.Chain(r.Middlewares(), final)(context.Background(), c); err != nil {
		t.Fatal(err)
	}

	select {
	case e := <-events:
		if e.DeniedBy != Name || e.DenyReason != ReasonNotInList {
			t.Errorf("DeniedBy=%q DenyReason=%q", e.DeniedBy, e.DenyReason)
		}
		if e.Meta[MetaCause] != CauseNotInList || e.Meta[MetaMatched] != "risk=high" || e.Meta[MetaDecision] != "denied" {
			t.Errorf("Meta=%v", e.Meta)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("audit event not delivered")
	}
}
