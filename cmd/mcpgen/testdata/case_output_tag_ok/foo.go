package case_output_tag_ok

// Result 的说明里 = 出现在第一个空白之后，jsonschema-go 接受。
type Result struct {
	Util float64 `json:"util" jsonschema:"利用率 util = max(in,out)/容量"`
	Note string  `json:"note,omitempty" jsonschema:"a b=c"`
}

// Get 返回结果。
//
// mcp:tool
func Get() Result { return Result{} }
