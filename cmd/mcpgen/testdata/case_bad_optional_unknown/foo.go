package case_bad_optional_unknown

import "context"

// BadOptional mcp:optional 写了不存在的形参（含 ctx），必须报错而非静默忽略。
//
// mcp:tool
// mcp:optional=limt
func BadOptional(ctx context.Context, limit int) error { _ = ctx; return nil }
