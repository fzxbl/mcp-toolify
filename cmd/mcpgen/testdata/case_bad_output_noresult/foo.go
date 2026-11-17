package case_bad_output_noresult

// NoResult 只返回 error，没有可输出的值。
//
// mcp:tool
// mcp:output=text
func NoResult() error { return nil }
