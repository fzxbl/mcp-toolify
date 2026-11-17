// Package runtime provides the hand-written runtime substrate for the
// auto-generated MCP tool registrations under mcp/tools.
package runtime

import (
	"encoding/json"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ToolError converts a Go error into an IsError CallToolResult so callers can
// distinguish tool failures from protocol-level errors.
func ToolError(err error) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}},
	}
}

// ToolText 构造一个成功态的纯文本工具结果，供插件自注册的 MCP 工具使用
// （TextResult 是链上的 *Result 形式，这里要的是 handler 直接返回的 SDK 结果）。
func ToolText(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: text}},
	}
}

// ToolJSONText 构造一个成功态的纯文本工具结果：字符串原样输出，其他值输出
// 2 空格缩进的 JSON；不带 structuredContent。供 mcp:output=text 的生成代码使用，
// 用于需要逐字复刻既有服务文本输出的工具。序列化失败时返回错误结果。
func ToolJSONText(v any) *mcp.CallToolResult {
	if s, ok := v.(string); ok {
		return ToolText(s)
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return ToolError(fmt.Errorf("marshal tool result: %w", err))
	}
	return ToolText(string(b))
}
