package case_bad_output_tag_nested

// Row 在切片元素里，校验必须递归到嵌套类型。
type Row struct {
	Kind string `json:"kind" jsonschema:"kind=onprem/cloud"`
}

// List 是返回值。
type List struct {
	Rows []Row `json:"rows" jsonschema:"所有行"`
}

// All 返回列表。
//
// mcp:tool
func All() *List { return &List{} }
