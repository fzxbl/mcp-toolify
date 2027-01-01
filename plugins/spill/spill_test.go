package spill

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/fzxbl/mcp-toolify/runtime"
)

// newTestStore 造一个临时目录上的 store，用例结束时停 GC。
func newTestStore(t *testing.T, ttl, gcEvery time.Duration) *store {
	t.Helper()
	st, err := newStore(t.TempDir(), ttl, gcEvery, quota{}, nil)
	if err != nil {
		t.Fatalf("newStore: %v", err)
	}
	t.Cleanup(st.close)
	return st
}

// withBaseURL 把对外入口与副本身份设成 base（进程级全局），用例结束后恢复。
//
// 两个地址都要设：PublicBaseURL 决定 URLFor 的 host；SelfAddr 决定 owned id 归属。
// 只设 SelfAddr 时，若前序用例留下了 PublicBaseURL，下载 URL 会指向错误的 host。
func withBaseURL(t *testing.T, base string) {
	t.Helper()
	oldAddr, oldBase := runtime.SelfHostPort(), runtime.PublicBaseURL()
	oldPrefix := runtime.RoutePath(downloadPath)
	_ = runtime.SetRoutePrefixForTest("")
	runtime.SetPublicBaseURL(base)
	runtime.SetSelfAddr(strings.TrimPrefix(base, "http://"))
	t.Cleanup(func() {
		runtime.SetSelfAddr(oldAddr)
		runtime.SetPublicBaseURL(oldBase)
		// 尽量还原前缀：空串表示挂在根上。
		if strings.HasPrefix(oldPrefix, "/mcp/plugin") {
			_ = runtime.SetRoutePrefixForTest("/mcp/plugin")
		} else {
			_ = runtime.SetRoutePrefixForTest("")
		}
	})
}

// captureLog 把标准库日志重定向到 buf，返回恢复函数。
func captureLog(buf *strings.Builder) func() {
	log.SetOutput(buf)
	return func() { log.SetOutput(os.Stderr) }
}

// okOptions 返回规整化后的合法配置。
func okOptions(t *testing.T, s Section) options {
	t.Helper()
	o, err := s.normalize()
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	return o
}

// testOwner 是单测里统一的属主：token 用途名 ops-agent、无身份
// （基座默认不信任身份头，这就是常态形状）。
var testOwner = fileOwner{Token: "ops-agent"}

// textCall 造一条 tools/call 的 Call，带上调用主体（落盘要记属主）。
func textCall(tool string) *runtime.Call {
	return &runtime.Call{Method: "tools/call", Tool: tool,
		Subject: &runtime.Subject{Token: testOwner.Token}}
}

// ownedRequest 造一条带调用主体的下载请求。线上是基座的 HTTP 认证层注入 Subject，
// 直接调 handler 的用例要自己注入，否则请求主体为空、属主判定必然拒绝。
func ownedRequest(id string, own fileOwner) *http.Request {
	return ownedRequestAt(downloadPath+id, own)
}

// ownedRequestAt 同上，但指定完整请求路径：宿主用 Registry.Mount 换了挂载点时，
// 线上请求带的是**加过前缀的实际路径**，owner 路由也按实际路径匹配。
func ownedRequestAt(path string, own fileOwner) *http.Request {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	return req.WithContext(runtime.WithSubject(req.Context(),
		&runtime.Subject{Token: own.Token, ID: own.Subject}))
}

// downloadEntry 返回**生产形态**的下载入口：跨副本转发不在本插件里，而在基座交给宿主的
// 那一层——Registry.Routes() 会把插件路由包进 runtime.WithPathOwnerRouting，配合
// Install 里登记的提取器完成反代。凡是要验「归属别的副本时会不会转发」的用例都得走它，
// 直接调 downloadHandler() 只能验本副本自己的应答。
func downloadEntry(t *testing.T, st *store) http.Handler {
	t.Helper()
	runtime.ResetOwnerRoutedPathsForTest()
	t.Cleanup(runtime.ResetOwnerRoutedPathsForTest)
	runtime.RegisterOwnerRoutedRoute(downloadPath, st.downloadOwnerExtractor)
	return runtime.WithPathOwnerRouting(st.downloadHandler())
}

// resultText 取结果里第一段文本，非文本或空结果返回空串。
func resultText(t *testing.T, res *runtime.Result) string {
	t.Helper()
	if res == nil || res.Tool == nil || len(res.Tool.Content) == 0 {
		t.Fatalf("结果为空: %+v", res)
	}
	tc, ok := res.Tool.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("首段内容不是文本: %T", res.Tool.Content[0])
	}
	return tc.Text
}

// handlerReturning 构造一个固定返回 res 的链终点。
func handlerReturning(res *runtime.Result) runtime.Handler {
	return func(ctx context.Context, c *runtime.Call) (*runtime.Result, error) {
		return res, nil
	}
}

// TestSpillRewritesLargeResult：超过阈值的结果必须被改写成摘要 + 下载链接，
// 且原文不能再出现在返回值里（否则模型照样把几十兆吃进上下文）。
func TestSpillRewritesLargeResult(t *testing.T) {
	withBaseURL(t, "http://127.0.0.1:8011")
	st := newTestStore(t, time.Hour, time.Hour)
	big := strings.Repeat("x", 4096)
	mw := middleware(okOptions(t, Section{ThresholdBytes: 32}), st)
	h := mw(handlerReturning(&runtime.Result{Tool: &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: big}},
	}}))

	res, err := h(context.Background(), textCall("a.read"))
	if err != nil {
		t.Fatalf("handler: %v", err)
	}
	text := resultText(t, res)
	if strings.Contains(text, big) {
		t.Errorf("返回值里仍有大结果原文（len=%d）", len(text))
	}
	if !strings.Contains(text, "http://127.0.0.1:8011/spill/") {
		t.Errorf("摘要里没有下载 URL: %s", text)
	}
	if strings.Contains(text, "Authorization") {
		t.Errorf("公开下载不应再要求 Authorization: %s", text)
	}
	if len(res.Tool.Content) != 1 {
		t.Errorf("改写后的结果应只有一段摘要文本，实际 %d 段", len(res.Tool.Content))
	}
}

// TestSpillKeepsSmallResult：阈值以内的结果必须原样透传（同一个指针，一个字节都不改）。
func TestSpillKeepsSmallResult(t *testing.T) {
	st := newTestStore(t, time.Hour, time.Hour)
	orig := runtime.TextResult("small")
	mw := middleware(okOptions(t, Section{ThresholdBytes: 1024}), st)
	res, err := mw(handlerReturning(orig))(context.Background(), textCall("a.read"))
	if err != nil {
		t.Fatalf("handler: %v", err)
	}
	if res != orig {
		t.Fatalf("小结果必须原样透传，实际被改写: %+v", res)
	}
	if resultText(t, res) != "small" {
		t.Errorf("内容被改动: %q", resultText(t, res))
	}
}

// TestSpillCountsNonTextContent：判定必须按**结果总字节**算，覆盖图片与嵌入资源。
// 只看 *mcp.TextContent 的实现会让一张 8MB base64 图片整份流进上下文——
// 那正是 audit 的预裁剪拦不住、必须由 spill 兜住的那一类。
func TestSpillCountsNonTextContent(t *testing.T) {
	withBaseURL(t, "http://127.0.0.1:8011")
	blob := []byte(strings.Repeat("i", 4096))
	cases := []struct {
		name    string
		content mcp.Content
	}{
		{"image", &mcp.ImageContent{MIMEType: "image/png", Data: blob}},
		{"audio", &mcp.AudioContent{MIMEType: "audio/wav", Data: blob}},
		{"embedded blob", &mcp.EmbeddedResource{Resource: &mcp.ResourceContents{
			URI: "file:///big.bin", MIMEType: "application/octet-stream", Blob: blob}}},
		{"embedded text", &mcp.EmbeddedResource{Resource: &mcp.ResourceContents{
			URI: "file:///big.txt", MIMEType: "text/plain", Text: string(blob)}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st := newTestStore(t, time.Hour, time.Hour)
			mw := middleware(okOptions(t, Section{ThresholdBytes: 1024}), st)
			res, err := mw(handlerReturning(&runtime.Result{Tool: &mcp.CallToolResult{
				Content: []mcp.Content{c.content},
			}}))(context.Background(), textCall("a.read"))
			if err != nil {
				t.Fatalf("handler: %v", err)
			}
			if len(res.Tool.Content) != 1 {
				t.Fatalf("应被改写成一段摘要，实际 %d 段", len(res.Tool.Content))
			}
			if _, ok := res.Tool.Content[0].(*mcp.TextContent); !ok {
				t.Fatalf("非文本大结果没有落盘，仍是 %T", res.Tool.Content[0])
			}
			if !strings.Contains(resultText(t, res), "/spill/") {
				t.Errorf("摘要里没有 spill 链接: %s", resultText(t, res))
			}
		})
	}
}

func TestSpillReplacesStructuredContentWithReference(t *testing.T) {
	withBaseURL(t, "http://127.0.0.1:8011")
	st := newTestStore(t, time.Hour, time.Hour)
	payload := json.RawMessage(`{"result":"` + strings.Repeat("s", 4096) + `"}`)
	mw := middleware(okOptions(t, Section{ThresholdBytes: 1024}), st)
	res, err := mw(handlerReturning(&runtime.Result{Tool: &mcp.CallToolResult{
		Content:           []mcp.Content{&mcp.TextContent{Text: string(payload)}},
		StructuredContent: payload,
	}}))(context.Background(), textCall("a.read"))
	if err != nil {
		t.Fatalf("handler: %v", err)
	}
	ref := res.Tool.StructuredContent.(spilledResult).Spill
	if ref.ID == "" || ref.SizeBytes <= int64(len(payload)) || ref.Format != FormatJSON ||
		!strings.Contains(ref.DownloadURL, ref.ID) || !strings.Contains(resultText(t, res), ref.ID) {
		t.Fatalf("invalid reference: %+v", ref)
	}
}

// TestSpillMeasuresStructuredOnly：payload 只在 StructuredContent 里（手写工具
// 自行设置 Content 时会这样）也必须被算进总字节。
func TestSpillMeasuresStructuredOnly(t *testing.T) {
	withBaseURL(t, "http://127.0.0.1:8011")
	st := newTestStore(t, time.Hour, time.Hour)
	mw := middleware(okOptions(t, Section{ThresholdBytes: 1024}), st)
	res, err := mw(handlerReturning(&runtime.Result{Tool: &mcp.CallToolResult{
		Content:           []mcp.Content{&mcp.TextContent{Text: "见 structuredContent"}},
		StructuredContent: map[string]any{"rows": strings.Repeat("r", 4096)},
	}}))(context.Background(), textCall("a.read"))
	if err != nil {
		t.Fatalf("handler: %v", err)
	}
	if res.Tool.StructuredContent.(spilledResult).Spill.ID == "" || !strings.Contains(resultText(t, res), "/spill/") {
		t.Errorf("只在 structuredContent 里的大结果没有落盘: %+v", res.Tool)
	}
}

// TestSpillSkipsListResults：非 tools/call 的结果不落盘——把 tools/list
// 换成下载链接等于把工具清单藏起来。
func TestSpillSkipsListResults(t *testing.T) {
	st := newTestStore(t, time.Hour, time.Hour)
	mw := middleware(okOptions(t, Section{ThresholdBytes: 8}), st)
	listRes := runtime.ListResult(&mcp.ListToolsResult{})
	got, err := mw(handlerReturning(listRes))(context.Background(),
		&runtime.Call{Method: "tools/list"})
	if err != nil || got != listRes {
		t.Errorf("tools/list 结果必须原样透传: got=%p err=%v", got, err)
	}
}

// TestSpillsErrorResults 覆盖 I4：错误态的大结果也必须落盘。
// 否则「5MiB 的错误文案原样进上下文」就是一条静默的超大路径，与「没有静默这一档」的
// 承诺自相矛盾。落盘后仍要保留 IsError。
func TestSpillsErrorResults(t *testing.T) {
	withBaseURL(t, "http://127.0.0.1:8011")
	st := newTestStore(t, time.Hour, time.Hour)
	huge := strings.Repeat("e", 5<<20)
	res, err := middleware(okOptions(t, Section{}), st)(
		handlerReturning(&runtime.Result{Tool: &mcp.CallToolResult{IsError: true,
			Content: []mcp.Content{&mcp.TextContent{Text: huge}}}}))(
		context.Background(), textCall("a.read"))
	if err != nil {
		t.Fatalf("handler: %v", err)
	}
	text := resultText(t, res)
	if strings.Contains(text, huge) {
		t.Error("错误态的大结果原样返回了（静默的超大路径）")
	}
	if !strings.Contains(text, downloadPath) {
		t.Errorf("错误态大结果没有落盘: %.200s", text)
	}
	if !res.Tool.IsError {
		t.Error("改写后丢了 IsError：模型会把落盘摘要当成成功结果")
	}
}

// TestSpillWriteFailureIsExplicit：落盘失败不得静默把超大结果原样返回。
// deny（默认）拒绝返回未落盘的大结果，warn 保留结果但必然打告警日志。
func TestSpillWriteFailureIsExplicit(t *testing.T) {
	big := &runtime.Result{Tool: &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: strings.Repeat("x", 4096)}}}}

	t.Run("deny", func(t *testing.T) {
		st := newTestStore(t, time.Hour, time.Hour)
		breakStore(t, st)
		var logged strings.Builder
		defer captureLog(&logged)()

		res, err := middleware(okOptions(t, Section{ThresholdBytes: 32, OnError: OnErrorDeny}), st)(
			handlerReturning(big))(context.Background(), textCall("a.read"))
		if err == nil {
			t.Fatalf("deny 下落盘失败必须报错，实际 res=%+v", res)
		}
		if res != nil {
			t.Errorf("deny 下不得把未落盘的大结果交出去: %+v", res)
		}
		if !strings.Contains(logged.String(), "spill") {
			t.Errorf("落盘失败必须留日志: %q", logged.String())
		}
	})

	t.Run("warn", func(t *testing.T) {
		st := newTestStore(t, time.Hour, time.Hour)
		breakStore(t, st)
		var logged strings.Builder
		defer captureLog(&logged)()

		res, err := middleware(okOptions(t, Section{ThresholdBytes: 32, OnError: OnErrorWarn}), st)(
			handlerReturning(big))(context.Background(), textCall("a.read"))
		if err != nil || res != big {
			t.Fatalf("warn 下应保留原结果: res=%p err=%v", res, err)
		}
		if !strings.Contains(logged.String(), "spill") {
			t.Errorf("warn 下落盘失败必须打告警日志: %q", logged.String())
		}
	})
}

// breakStore 制造「建文件」阶段的落盘失败：关掉目录句柄，之后任何 root 操作都会
// 明确失败。改成关句柄而不是改 st.dir —— 文件操作已经不走绝对路径了（复审 I-1）。
func breakStore(t *testing.T, st *store) {
	t.Helper()
	if err := st.root.Close(); err != nil {
		t.Fatalf("close root: %v", err)
	}
}

func TestSpillExploreChecksOwnerAndPreservesEnvelope(t *testing.T) {
	st := hostStore(t)
	owner := &runtime.Subject{Token: "ops", ID: "alice"}
	ctx := runtime.WithSubject(t.Context(), owner)
	payload := map[string]any{"rows": strings.Repeat("x", 4300)}
	mw := middleware(okOptions(t, Section{ThresholdBytes: 512}), st)
	orig := &runtime.Result{Tool: &mcp.CallToolResult{StructuredContent: payload}}
	res, err := mw(handlerReturning(orig))(ctx, &runtime.Call{Tool: "test", Method: "tools/call", Subject: owner})
	if err != nil {
		t.Fatal(err)
	}
	ref := res.Tool.StructuredContent.(spilledResult).Spill
	req := exploreInput{ID: ref.ID, Op: opJQ, JqExpr: ".structuredContent.rows | length"}
	out, err := explore(ctx, req)
	if err != nil || out["values"].([]string)[0] != "4300" {
		t.Fatalf("jq: %v %v", out, err)
	}
	raw, err := PutFor(owner, "stdout", FormatText, []byte("row\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{raw, ref.ID} {
		for _, other := range []*runtime.Subject{{Token: "ops", ID: "bob"}, {Token: "another", ID: "alice"}, {Token: "ops"}} {
			if _, err := explore(runtime.WithSubject(t.Context(), other), exploreInput{ID: id, Op: opStat}); err == nil {
				t.Fatal("another caller could read a private spill")
			}
		}
	}
}

func TestSpillSchemaKeepsLocalDefinitions(t *testing.T) {
	original := &mcp.Tool{Name: "read", OutputSchema: map[string]any{
		"type": "object", "required": []string{"value"}, "additionalProperties": false,
		"$defs":      map[string]any{"item": map[string]any{"type": "integer"}},
		"properties": map[string]any{"value": map[string]any{"$ref": "#/$defs/item"}},
	}}
	list := &mcp.ListToolsResult{Tools: []*mcp.Tool{original}}
	if err := advertiseSpill(list); err != nil {
		t.Fatal(err)
	}
	if list.Tools[0] == original {
		t.Fatal("mutated registered tool")
	}
	s := list.Tools[0].OutputSchema.(*jsonschema.Schema)
	v, err := s.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	if v.Validate(map[string]any{"value": 1}) != nil || v.Validate(map[string]any{"value": "bad"}) == nil || v.Validate(map[string]any{"spill": map[string]any{}}) == nil {
		t.Fatal("invalid inline/spill schema")
	}
}
