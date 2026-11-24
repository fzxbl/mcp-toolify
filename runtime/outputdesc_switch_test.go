package runtime

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type odSwitchOut struct {
	Name string `json:"name" jsonschema:"资源名"`
}

// odSwitchRegistrar 模拟生成代码：注册时把 OutputDesc 拼进描述。
func odSwitchRegistrar(s *mcp.Server, opts RegisterOptions) {
	if opts.Allow("pkg", nil) {
		AddTool(s, &mcp.Tool{Name: "pkg.get", Description: "取资源。" + OutputDesc[odSwitchOut]()},
			func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
				return nil, odSwitchOut{}, nil
			}, "pkg", nil)
	}
}

func writeTOML(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "mcp.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const odSwitchTokens = "[[tokens]]\ntoken = \"t\"\nname = \"t\"\napplicant = \"t\"\nallow = [\"\"]\n"

// listedDesc 走真实路径：Handlers 构建（含 loadBase 与配置认领检查），再带 token 调 tools/list。
func listedDesc(t *testing.T, cfgPath string) string {
	t.Helper()
	r := New(Config{ConfigPath: cfgPath}, odSwitchRegistrar)
	t.Cleanup(func() { r.RunStop(context.Background()) })
	h, _, err := r.Handlers()
	if err != nil {
		t.Fatalf("Handlers: %v", err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodPost, srv.URL,
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer t")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	payload := string(raw)
	for _, line := range strings.Split(payload, "\n") {
		if strings.HasPrefix(line, "data: ") {
			payload = strings.TrimPrefix(line, "data: ")
		}
	}
	var msg struct {
		Result struct {
			Tools []struct{ Description string } `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(payload), &msg); err != nil || len(msg.Result.Tools) != 1 {
		t.Fatalf("tools/list: %v %s", err, raw)
	}
	return msg.Result.Tools[0].Description
}

// 默认关：不写 output_desc 时描述里没有返回说明，避免上下文暴涨。
func TestOutputDescSwitch_DefaultOff(t *testing.T) {
	d := listedDesc(t, writeTOML(t, odSwitchTokens))
	if strings.Contains(d, "返回:") || d != "取资源。" {
		t.Fatalf("default should not append output desc: %q", d)
	}
}

// output_desc = true 才追加；该键被基座认领，不会触发「无人认领的配置项」。
func TestOutputDescSwitch_On(t *testing.T) {
	d := listedDesc(t, writeTOML(t, "output_desc = true\n"+odSwitchTokens))
	if !strings.Contains(d, "返回: {name: string 资源名}") {
		t.Fatalf("output_desc=true should append: %q", d)
	}
}

func TestOutputDescSwitch_ExplicitOff(t *testing.T) {
	d := listedDesc(t, writeTOML(t, "output_desc = false\n"+odSwitchTokens))
	if strings.Contains(d, "返回:") {
		t.Fatalf("output_desc=false should not append: %q", d)
	}
}

// 配置文件读不到 / 写错时，开关按默认关处理，错误留给 Mount/Handlers 统一报（New 不 panic、不提前失败）。
func TestOutputDescSwitch_BadConfigDeferred(t *testing.T) {
	r := New(Config{ConfigPath: filepath.Join(t.TempDir(), "missing.toml")}, odSwitchRegistrar)
	defer r.RunStop(context.Background())
	if _, _, err := r.Handlers(); err == nil {
		t.Fatal("missing config should still fail at build time")
	}
	r2 := New(Config{ConfigPath: writeTOML(t, "output_desc = \"yes\"\n"+odSwitchTokens)}, odSwitchRegistrar)
	defer r2.RunStop(context.Background())
	if _, _, err := r2.Handlers(); err == nil || !strings.Contains(err.Error(), "output_desc") {
		t.Fatalf("wrong type should fail at build time mentioning output_desc, got %v", err)
	}
}
