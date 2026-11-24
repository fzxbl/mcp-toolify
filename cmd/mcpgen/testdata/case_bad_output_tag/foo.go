package case_bad_output_tag

// Result 的 Ratio 说明以「WORD=」开头（第一个空白前出现 =），jsonschema-go 会拒绝推导。
type Result struct {
	Ratio float64 `json:"ratio" jsonschema:"成功率0..1，1=无丢包"`
}

// Get 返回一个比例。
//
// mcp:tool
func Get() (Result, error) { return Result{}, nil }
