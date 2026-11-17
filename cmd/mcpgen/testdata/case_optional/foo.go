package case_optional

import "context"

// Search 搜索。
//
// param: query — 关键词
// param: limit — 返回条数，默认 10
// param: from — 起始日期
// param: cats — 分类过滤
// param: strict — 是否严格匹配
//
// mcp:tool
// mcp:optional=limit
// mcp:optional=cats
func Search(ctx context.Context, query string, limit int, from *string, cats []string, strict bool) (string, error) {
	_ = ctx
	return query, nil
}

// Plain 无可选参数。
//
// mcp:tool
func Plain(id string) (string, error) { return id, nil }
