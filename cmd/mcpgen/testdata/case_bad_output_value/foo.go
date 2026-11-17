package case_bad_output_value

// BadOutput mcp:output 只支持 text。
//
// mcp:tool
// mcp:output=json
func BadOutput() (string, error) { return "", nil }
