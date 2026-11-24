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

// Profile 带字段说明，验证 text 双非 error 返回值的 OutputDesc 形状。
type Profile struct {
	Name string `json:"name" jsonschema:"名字"`
}

// Duo text 输出 + 恰好两个非 error 返回值：输出的是 {"p":..,"extra":..} map，
// OutputDesc 形状必须是该 map，而不能被覆盖成只有第一个返回值 Profile。
//
// mcp:tool
// mcp:output=text
func Duo(x int) (p Profile, extra string) { return Profile{Name: "n"}, "e" }

// Structured 未标注 output，保持结构化输出。
//
// mcp:tool
func Structured(x int) (int, error) { return x, nil }
