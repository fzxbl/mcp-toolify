package case_output_unexported

// thing 是未导出的返回类型：生成的 tools 包无法引用 src.thing，
// 因此不能把它嵌入 runtime.OutputDesc[...]()，否则生成代码无法编译。
type thing struct {
	Name string `json:"name" jsonschema:"名字"`
}

// Get 返回未导出类型的 struct 直出工具。
//
// mcp:tool
func Get() thing { return thing{Name: "x"} }

// GetErr 返回未导出类型 + error。
//
// mcp:tool
func GetErr() (thing, error) { return thing{Name: "y"}, nil }

// Pair 多返回值中含未导出类型。
//
// mcp:tool
func Pair() (a thing, b int) { return thing{Name: "z"}, 1 }

// Wrapped 未导出类型的切片走 {"result": ...} 包装。
//
// mcp:tool
func Wrapped() []thing { return []thing{{Name: "w"}} }
