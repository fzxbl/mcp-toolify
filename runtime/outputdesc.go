package runtime

import (
	"context"
	"log/slog"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/BurntSushi/toml"
	"github.com/google/jsonschema-go/jsonschema"
)

const (
	// outputDescPrefix 与 mcpgen normalizeDesc 的段落分隔「 | 」一致。
	outputDescPrefix = " | 返回: "
	// outputDescDefsPrefix 引出共享类型的定义段。
	outputDescDefsPrefix = " | 其中 "
	// outputDescSafetyDepth 只防病态类型无限展开；正常返回类型远到不了这一层。
	// 递归类型由 jsonschema-go 报 cycle，走不到渲染。
	outputDescSafetyDepth = 32
	// sharedMark 是写进共享类型 schema Title 的标记前缀，渲染时据此认出类型名。
	// Title 只在本函数内部使用，不会进入 inputSchema / outputSchema。
	sharedMark = "\x00mcp-toolify-shared:"
)

// outputDescEnabled 控制 OutputDesc 是否产出内容，来自 mcp.toml 顶层的 output_desc（默认 false）。
// 关闭时 OutputDesc 恒返回 ""：返回字段说明会显著增加 tools/list 的体积，由部署方按需打开。
var outputDescEnabled atomic.Bool

// SetOutputDescEnabled 打开或关闭返回字段说明。通常不必直接调用：New 会按 mcp.toml 的 output_desc 设置；
// 不经 New 自行组装（如 cmd/listtools）时用它。须在工具注册之前调用。
func SetOutputDescEnabled(on bool) { outputDescEnabled.Store(on) }

// peekOutputDesc 只读配置文件里顶层的 output_desc；文件不存在、解析失败或类型不对都返回 false。
// 完整校验（含报错）由 loadBase 负责。
func peekOutputDesc(path string) bool {
	if path == "" {
		return false
	}
	var v struct {
		OutputDesc bool `toml:"output_desc"`
	}
	if _, err := toml.DecodeFile(path, &v); err != nil {
		return false
	}
	return v.OutputDesc
}

// outputDescMaxRunes 是整段返回说明的长度上限（按 rune 计，含前缀与省略号）；0 表示不限制（默认）。
var outputDescMaxRunes atomic.Int64

// SetOutputDescMaxRunes 设置返回说明的长度上限；n <= 0 表示不限制（默认）。
// 通常不必直接调用：NewRegistry 会按 Config.OutputDescMaxRunes 设置。
// 必须在工具注册（生成代码里的 RegisterAll）之前设置才对这些工具生效。
func SetOutputDescMaxRunes(n int) {
	if n < 0 {
		n = 0
	}
	outputDescMaxRunes.Store(int64(n))
}

// OutputDesc 把工具返回值 T 的结构渲染成一段紧凑说明，供生成代码追加到工具
// description 末尾。默认关闭（返回 ""），在 mcp.toml 顶层写 output_desc = true 打开。例如：
//
//	" | 返回: {name: string 资源名; items?: [Item]; last: Item 最近一条} | 其中 Item: {id: string 条目ID}"
//
// 字段说明来自 `jsonschema:"..."` tag，与入参 schema 同一套规则（jsonschema-go 推导）。
// 不声明 outputSchema，因此只影响 description，不影响 structuredContent。
//
//   - 不按深度截断，正常类型逐层展开到底。
//   - 在返回结构里被引用两次及以上的具名 struct 只展开一次：引用处写类型名，
//     定义按首次出现顺序放在末尾的「其中」段。只引用一次的照常内联。
//   - 默认不限长度；宿主可用 Config.OutputDescMaxRunes 设上限，超出时截断并打 Warn。
//
// 整段没有任何字段说明时返回 ""（只有字段名和类型时不追加）。类型无法推导时（如 tag 以
// 「WORD=」开头、递归类型、chan/func）返回 "" 并打 Warn，不 panic。
func OutputDesc[T any]() string {
	if !outputDescEnabled.Load() {
		return ""
	}
	t := reflect.TypeFor[T]()
	shared := sharedStructs(t)
	opts, err := sharedTypeSchemas(shared)
	if err == nil {
		var s *jsonschema.Schema
		if s, err = jsonschema.ForType(t, opts); err == nil {
			return limitOutputDesc(t, renderOutputDesc(s))
		}
	}
	logf(context.Background(), slog.LevelWarn,
		"[mcp] output desc: 推导返回类型 %v 的 schema 失败，工具描述里不会出现返回字段说明: %v", t, err)
	return ""
}

// limitOutputDesc 按 Config.OutputDescMaxRunes 截断；默认不限。
func limitOutputDesc(t reflect.Type, out string) string {
	max := int(outputDescMaxRunes.Load())
	if max <= 0 || utf8.RuneCountInString(out) <= max {
		return out
	}
	logf(context.Background(), slog.LevelWarn,
		"[mcp] output desc: 返回类型 %v 的说明长 %d 字，超过上限 %d，已截断（调大 Config.OutputDescMaxRunes 或设为 0 取消限制）",
		t, utf8.RuneCountInString(out), max)
	return truncateRunes(out, max)
}

// sharedStructs 按「叶子在前」的顺序返回返回结构里被引用两次及以上的具名 struct（不含顶层类型本身），
// 以及每个类型首次出现的位置（决定「其中」段的顺序）。
//
// 引用计数按「每个共享类型的定义只展开一次」来数：某类型第二次被引用时不再往下数它的字段。
func sharedStructs(root reflect.Type) []sharedType {
	count := map[reflect.Type]int{}
	first := map[reflect.Type]int{}
	var post []reflect.Type // 后序：子类型先于父类型
	pos := 0
	var walk, walkFields func(t reflect.Type, stack map[reflect.Type]bool)
	walk = func(t reflect.Type, stack map[reflect.Type]bool) {
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		switch t.Kind() {
		case reflect.Slice, reflect.Array, reflect.Map:
			walk(t.Elem(), stack)
			return
		case reflect.Struct:
		default:
			return
		}
		if stack[t] {
			return // 递归类型：jsonschema-go 会报 cycle，这里只防死循环（含顶层类型自引用）
		}
		if t.Name() != "" && t.PkgPath() != "" && t != root {
			count[t]++
			if count[t] > 1 {
				return
			}
			first[t] = pos
			pos++
			defer func() { post = append(post, t) }()
		}
		stack[t] = true
		defer delete(stack, t)
		walkFields(t, stack)
	}
	// walkFields 遍历 struct 的字段。没有 json 名的内嵌 struct 字段会提升到外层（encoding/json 规则），
	// 它不是一处「引用」：不计数，直接走它的字段——jsonschema-go 也不接受用 TypeSchemas 覆盖内嵌类型。
	walkFields = func(t reflect.Type, stack map[reflect.Type]bool) {
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if !f.IsExported() && !f.Anonymous {
				continue
			}
			tag := f.Tag.Get("json")
			if tag == "-" {
				continue
			}
			if f.Anonymous && strings.Split(tag, ",")[0] == "" {
				ft := f.Type
				for ft.Kind() == reflect.Pointer {
					ft = ft.Elem()
				}
				if ft.Kind() == reflect.Struct {
					if !stack[ft] {
						stack[ft] = true
						walkFields(ft, stack)
						delete(stack, ft)
					}
					continue
				}
			}
			walk(f.Type, stack)
		}
	}
	walk(root, map[reflect.Type]bool{})
	var out []sharedType
	for _, t := range post {
		if count[t] >= 2 {
			out = append(out, sharedType{t: t, order: first[t]})
		}
	}
	return out
}

type sharedType struct {
	t     reflect.Type
	order int
}

// sharedTypeSchemas 为共享类型预先推导 schema，在 Title 里写上标记，作为 TypeSchemas 交给 jsonschema-go：
// 之后推导整棵返回类型时，这些类型的每一处引用都会带着标记。按叶子在前的顺序逐个推导，
// 让共享类型内部引用的其他共享类型同样带标记。
func sharedTypeSchemas(shared []sharedType) (*jsonschema.ForOptions, error) {
	if len(shared) == 0 {
		return nil, nil
	}
	opts := &jsonschema.ForOptions{TypeSchemas: map[reflect.Type]*jsonschema.Schema{}}
	for _, st := range shared {
		s, err := jsonschema.ForType(st.t, opts)
		if err != nil {
			return nil, err
		}
		s.Title = sharedMark + strconv.Itoa(st.order) + ":" + st.t.Name()
		opts.TypeSchemas[st.t] = s
	}
	return opts, nil
}

// sharedName 解析共享类型标记，返回首次出现顺序与类型名。
func sharedName(s *jsonschema.Schema) (order int, name string, ok bool) {
	if s == nil || !strings.HasPrefix(s.Title, sharedMark) {
		return 0, "", false
	}
	num, name, ok := strings.Cut(strings.TrimPrefix(s.Title, sharedMark), ":")
	if !ok {
		return 0, "", false
	}
	order, err := strconv.Atoi(num)
	if err != nil {
		return 0, "", false
	}
	return order, name, true
}

// renderOutputDesc 渲染 schema；没有任何 description 时返回 ""。
func renderOutputDesc(s *jsonschema.Schema) string {
	r := &descRenderer{defs: map[string]*jsonschema.Schema{}, order: map[string]int{}}
	var b strings.Builder
	r.node(&b, s, 1, true)
	// 定义段：被引用到的共享类型按首次出现顺序写出；定义体里引用到的其他共享类型可能继续加入。
	var defs strings.Builder
	written := map[string]bool{}
	for {
		names := r.pending(written)
		if len(names) == 0 {
			break
		}
		for _, name := range names {
			written[name] = true
			if defs.Len() > 0 {
				defs.WriteString("; ")
			}
			defs.WriteString(name)
			defs.WriteString(": ")
			r.node(&defs, r.defs[name], 1, true)
		}
	}
	if !r.hasDesc {
		return ""
	}
	out := outputDescPrefix + b.String()
	if defs.Len() > 0 {
		out += outputDescDefsPrefix + defs.String()
	}
	return out
}

type descRenderer struct {
	hasDesc bool
	defs    map[string]*jsonschema.Schema // 被引用到的共享类型名 → 定义体（不含字段级说明）
	order   map[string]int
}

// pending 返回已被引用、尚未写出定义的共享类型名（按首次出现顺序）。
func (r *descRenderer) pending(written map[string]bool) []string {
	var names []string
	for n := range r.defs {
		if !written[n] {
			names = append(names, n)
		}
	}
	sort.Slice(names, func(i, j int) bool { return r.order[names[i]] < r.order[names[j]] })
	return names
}

// node 写出一个节点：<type> 或 <type> <description>。
// isDef 为 true 表示正在写顶层或共享类型的定义体本身（不再替换成类型名）。
func (r *descRenderer) node(b *strings.Builder, s *jsonschema.Schema, depth int, isDef bool) {
	r.shape(b, s, depth, isDef)
	if s != nil && s.Description != "" {
		r.hasDesc = true
		b.WriteByte(' ')
		b.WriteString(s.Description)
	}
}

// shape 写出节点的类型部分（不含 description）。
func (r *descRenderer) shape(b *strings.Builder, s *jsonschema.Schema, depth int, isDef bool) {
	if s == nil || isUnrestricted(s) {
		b.WriteString("any")
		return
	}
	if !isDef {
		if order, name, ok := sharedName(s); ok {
			if _, seen := r.defs[name]; !seen {
				def := s.CloneSchemas()
				def.Description = "" // 引用处的说明属于字段，不属于类型
				r.defs[name], r.order[name] = def, order
			}
			b.WriteString(name)
			return
		}
	}
	typ := schemaType(s)
	if depth > outputDescSafetyDepth {
		b.WriteString(typ)
		return
	}
	switch {
	case typ == "object" && len(s.Properties) > 0:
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
			r.node(b, s.Properties[k], depth+1, false)
		}
		b.WriteByte('}')
	case typ == "object" && isMapValue(s.AdditionalProperties):
		b.WriteString("{*: ")
		r.node(b, s.AdditionalProperties, depth+1, false)
		b.WriteByte('}')
	case typ == "array" && s.Items != nil:
		b.WriteByte('[')
		r.node(b, s.Items, depth+1, false)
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
