package case_output_text

import "context"

// Status 返回状态。
//
// mcp:tool
// mcp:output=text
func Status(ctx context.Context, id string) (map[string]string, error) {
	_ = ctx
	return map[string]string{"id": id}, nil
}

// Hello 返回字符串。
//
// mcp:tool
// mcp:output=text
func Hello(name string) string { return "hi " + name }

// Pair 多返回值。
//
// mcp:tool
// mcp:output=text
func Pair(x int) (a int, b int, err error) { return x, x + 1, nil }

// Structured 未标注 output，保持结构化输出。
//
// mcp:tool
func Structured(x int) (int, error) { return x, nil }
