package runtime

import (
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"
)

const (
	// outputDescPrefix 与 mcpgen normalizeDesc 的段落分隔「 | 」一致。
	outputDescPrefix = " | 返回: "
	// outputDescMaxDepth 是 object/array 的最大展开层数（顶层 object 为第 1 层）。
	outputDescMaxDepth = 3
	// outputDescMaxRunes 是整段返回说明的长度上限（按 rune 计，含前缀与省略号）。
	outputDescMaxRunes = 1024
)

// OutputDesc 把工具返回值 T 的结构渲染成一段紧凑说明，供生成代码追加到工具
// description 末尾，例如：
//
//	" | 返回: {name: string 资源名; n: integer 副本数; items?: [{id: string}]}"
//
// 字段说明来自 `jsonschema:"..."` tag，与入参 schema 同一套规则（jsonschema-go 推导）。
// 不声明 outputSchema，因此只影响 description，不影响 structuredContent。
//
// 整段没有任何字段说明时返回 ""（只有字段名和类型时不追加）；类型无法推导
// （如递归类型、chan/func）时同样返回 ""，不 panic。
func OutputDesc[T any]() string {
	s, err := jsonschema.For[T](nil)
	if err != nil {
		return ""
	}
	return renderOutputDesc(s)
}

// renderOutputDesc 渲染 schema；没有任何 description 时返回 ""。
func renderOutputDesc(s *jsonschema.Schema) string {
	r := &descRenderer{}
	var b strings.Builder
	r.node(&b, s, 1)
	if !r.hasDesc {
		return ""
	}
	return truncateRunes(outputDescPrefix+b.String(), outputDescMaxRunes)
}

type descRenderer struct{ hasDesc bool }

// node 写出一个节点：<type> 或 <type> <description>。
func (r *descRenderer) node(b *strings.Builder, s *jsonschema.Schema, depth int) {
	r.shape(b, s, depth)
	if s != nil && s.Description != "" {
		r.hasDesc = true
		b.WriteByte(' ')
		b.WriteString(s.Description)
	}
}

// shape 写出节点的类型部分（不含 description）。
func (r *descRenderer) shape(b *strings.Builder, s *jsonschema.Schema, depth int) {
	if s == nil || isUnrestricted(s) {
		b.WriteString("any")
		return
	}
	switch typ := schemaType(s); {
	case typ == "object" && len(s.Properties) > 0:
		if depth > outputDescMaxDepth {
			b.WriteString("object")
			return
		}
		b.WriteByte('{')
		for i, k := range propertyKeys(s) {
			if i > 0 {
				b.WriteString("; ")
			}
			b.WriteString(k)
			if !slices.Contains(s.Required, k) {
				b.WriteByte('?')
			}
			b.WriteString(": ")
			r.node(b, s.Properties[k], depth+1)
		}
		b.WriteByte('}')
	case typ == "object" && isMapValue(s.AdditionalProperties):
		if depth > outputDescMaxDepth {
			b.WriteString("object")
			return
		}
		b.WriteString("{*: ")
		r.node(b, s.AdditionalProperties, depth+1)
		b.WriteByte('}')
	case typ == "array" && s.Items != nil:
		if depth > outputDescMaxDepth {
			b.WriteString("array")
			return
		}
		b.WriteByte('[')
		r.node(b, s.Items, depth+1)
		b.WriteByte(']')
	case typ != "":
		b.WriteString(typ)
	default:
		b.WriteString("any")
	}
}

// schemaType 返回节点的主类型；类型联合里忽略 "null"，剩多个时用 "|" 连接。
func schemaType(s *jsonschema.Schema) string {
	if s.Type != "" {
		return s.Type
	}
	var ts []string
	for _, t := range s.Types {
		if t != "null" {
			ts = append(ts, t)
		}
	}
	return strings.Join(ts, "|")
}

// propertyKeys 按 PropertyOrder（struct 字段顺序）返回属性名；缺失的按字典序补在后面。
func propertyKeys(s *jsonschema.Schema) []string {
	seen := make(map[string]bool, len(s.Properties))
	keys := make([]string, 0, len(s.Properties))
	for _, k := range s.PropertyOrder {
		if _, ok := s.Properties[k]; ok && !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	var rest []string
	for k := range s.Properties {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	return append(keys, rest...)
}

// isMapValue 判断 additionalProperties 是否描述 map 的值；struct 推导出的
// false schema（{"not": {}}）不算。
func isMapValue(ap *jsonschema.Schema) bool {
	if ap == nil {
		return false
	}
	return !(ap.Not != nil && isUnrestricted(ap.Not))
}

// truncateRunes 把 s 截到最多 max 个 rune；截断时末尾为「…」。
// max <= 0 时返回 ""，避免 runes[:max-1] 越界 panic。
func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return string(runes[:max-1]) + "…"
}
