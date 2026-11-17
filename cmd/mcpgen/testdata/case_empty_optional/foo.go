package case_empty_optional

// EmptyOptional 写了 mcp:optional 却没有给出形参名，必须报错。
//
// mcp:tool
// mcp:optional=
func EmptyOptional(limit int) error { return nil }
