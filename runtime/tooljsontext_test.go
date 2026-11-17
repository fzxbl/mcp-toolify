package runtime

import (
	"math"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func textOf(t *testing.T, r *mcp.CallToolResult) string {
	t.Helper()
	if len(r.Content) != 1 {
		t.Fatalf("content len = %d, want 1", len(r.Content))
	}
	tc, ok := r.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content[0] = %T, want *mcp.TextContent", r.Content[0])
	}
	return tc.Text
}

// 字符串原样输出，不再套一层 JSON 引号。
func TestToolJSONText_StringVerbatim(t *testing.T) {
	r := ToolJSONText("hello \"world\"")
	if r.IsError {
		t.Fatal("IsError = true")
	}
	if got := textOf(t, r); got != `hello "world"` {
		t.Errorf("text = %q", got)
	}
}

// 非字符串值输出 2 空格缩进的 JSON，且不带 structuredContent。
func TestToolJSONText_ValueIndentedJSON(t *testing.T) {
	r := ToolJSONText(map[string]any{"status": "ok", "n": 1})
	want := "{\n  \"n\": 1,\n  \"status\": \"ok\"\n}"
	if got := textOf(t, r); got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
	if r.StructuredContent != nil {
		t.Errorf("StructuredContent = %v, want nil", r.StructuredContent)
	}
}

// 序列化失败走错误结果，而不是 panic 或空文本。
func TestToolJSONText_MarshalErrorIsToolError(t *testing.T) {
	r := ToolJSONText(math.Inf(1))
	if !r.IsError {
		t.Errorf("IsError = false, want true; text = %q", textOf(t, r))
	}
}
