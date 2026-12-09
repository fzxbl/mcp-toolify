package main

import (
	"bytes"
	"embed"
	"fmt"
	"go/format"
	"go/types"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"text/template"
)

//go:embed tmpl/*.tmpl
var tmplFS embed.FS

type fieldData struct {
	GoName, GoType, JSONName, Description string
	OmitEmpty                             bool // 可选参数：json tag 带 omitempty，jsonschema-go 据此排除出 required
}

type toolData struct {
	ToolName    string
	HandlerName string
	Recv        string // 方法工具的接收者类型名；空表示包级函数
	InputType   string
	OutputType  string
	OutputZero  string
	OutputExpr  string
	// TextOutput 为 true（mcp:output=text）时 handler 返回 runtime.ToolJSONText(ValueExpr)，
	// 不下发 structuredContent；ValueExpr 是未包 {"result": ...} 的返回值表达式。
	TextOutput bool
	ValueExpr  string
	// NilZero 非空时（返回 *struct / map 直出），out 为 nil 先归一为该表达式（零值 / 空 map），
	// 保证 structuredContent 始终是 object，而不是 JSON null。
	NilZero string
	// OutputShape 非空时 Description 追加 runtime.OutputDesc[OutputShape]()：
	// 与 handler 实际输出 JSON 同形的类型（直出为返回类型本身，包 result /
	// 多返回值为匿名 struct），字段说明取自其 jsonschema tag。
	OutputShape string

	HasError       bool
	CallExpr       string
	DescriptionLit string
	LabelsLit      string // map[string]string{...} 或 nil
	InputFields    []fieldData
	// InputSchemaFunc 非空时显式设置 Tool.InputSchema: runtime.<InputSchemaFunc>[InputType]()。
	// 含可选参数用 InputSchema（可选字段放开 null，兼含 interface{} 放宽）；
	// 仅含 interface{} 入参沿用 AnyInputSchema，保持既有生成结果不变。
	InputSchemaFunc string
}

type fileData struct {
	PkgPath      string
	PkgName      string
	RegisterName string   // registerNameOf(PkgName)
	Imports      []string // 额外 import 路径（去重，排序），不含 src/runtime/mcp 等已硬编码项
	Tools        []toolData
	Recvs        []string // 方法工具用到的接收者类型名（排序去重）；Register_ 按此追加实例参数
}

func renderPackage(outDir string, cands []Candidate) error {
	if len(cands) == 0 {
		return nil
	}
	pkgPath := cands[0].Pkg
	pkgName := cands[0].PkgName
	fd := fileData{
		PkgPath:      pkgPath,
		PkgName:      pkgName,
		RegisterName: registerNameOf(pkgName),
		Recvs:        packageRecvs(cands),
	}
	imps := map[string]struct{}{}
	for _, c := range cands {
		td, err := buildToolData(c, pkgPath, imps)
		if err != nil {
			return fmt.Errorf("%s.%s: %w", c.PkgName, c.Name, err)
		}
		fd.Tools = append(fd.Tools, td)
		// 显式 mcp:import 声明的额外 import：供 mcp:bind 引用的外部包类型使用。
		for _, ip := range c.Imports {
			imps[ip] = struct{}{}
		}
		// 参数类型引用到的外部包 import 已由 typeExpr 在 buildToolData 中记录进 imps。
		// 返回值统一打包进 map[string]any，生成代码不直接引用其类型名，无需为其收集 import。
	}
	for k := range imps {
		fd.Imports = append(fd.Imports, k)
	}
	sort.Strings(fd.Imports)
	tmpl, err := template.ParseFS(tmplFS, "tmpl/tool.go.tmpl")
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, fd); err != nil {
		return err
	}
	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("format: %w\n--- raw output ---\n%s", err, buf.String())
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	out := filepath.Join(outDir, pkgName+"_gen.go")
	return os.WriteFile(out, formatted, 0o644)
}

// toolNameOf 返回候选的最终工具名：mcp:name 优先，否则 <包名>__<snake_case(函数名)>。
// 分隔符用 __ 而不是 .：多数 MCP 客户端与模型 API 只接受 ^[a-zA-Z0-9_-]{1,64}$；
// 用双下划线是因为包名与 snake_case 函数名本身都可能含 _，单个 _ 会让 a_b+C 与 a+BC 撞名。
// 重复检查与代码生成共用它，保证两者不会不一致。
func toolNameOf(c Candidate) string {
	if c.ToolName != "" {
		return c.ToolName
	}
	return c.PkgName + "__" + snakeCase(c.Name)
}

// packageRecvs 返回方法工具用到的接收者类型名（排序去重）；无方法工具时为 nil。
func packageRecvs(cands []Candidate) []string {
	seen := map[string]bool{}
	var out []string
	for _, c := range cands {
		if c.Recv != "" && !seen[c.Recv] {
			seen[c.Recv] = true
			out = append(out, c.Recv)
		}
	}
	sort.Strings(out)
	return out
}

// recvTools 返回接收者类型名 -> 依赖它的工具名（按源码顺序），供 nil 检查报错使用。
func recvTools(cands []Candidate) map[string][]string {
	out := map[string][]string{}
	for _, c := range cands {
		if c.Recv != "" {
			out[c.Recv] = append(out[c.Recv], toolNameOf(c))
		}
	}
	return out
}

// 以下 *Of 函数是生成标识符的唯一来源：渲染与 checkIdentCollisions 共用，避免两者分歧。

// handlerNameOf 返回候选的 handler 函数名。
func handlerNameOf(c Candidate) string {
	ident := c.Name
	if c.Recv != "" {
		ident = c.Recv + "_" + c.Name
	}
	return "handle_" + c.PkgName + "_" + ident
}

// inputTypeOf 返回候选的 input 结构体类型名。
func inputTypeOf(c Candidate) string {
	if c.Recv != "" {
		return exportName(c.PkgName) + "_" + c.Recv + "_" + c.Name + "Input"
	}
	return exportName(c.PkgName) + c.Name + "Input"
}

// registerNameOf 返回包的注册函数名。
func registerNameOf(pkgName string) string {
	return "Register_" + exportName(pkgName)
}

// implFieldOf 返回 Impls 聚合结构体中某接收者实例的字段名。
func implFieldOf(pkgName, recv string) string {
	return exportName(pkgName) + "_" + recv
}

func buildToolData(c Candidate, srcPkgPath string, imps map[string]struct{}) (toolData, error) {
	// 生成文件同属 tools 包，不同源包可能有同名函数（如 orders.Get
	// 与 users.Get），故 input 结构体名带上包名前缀；同包不同类型也可能有同名方法，
	// 故方法工具的标识符再带上接收者类型名。这些名字形式并不能靠分隔符保证互不相交
	// （如函数 Orders_Get 与方法 (*Orders).Get、混合大小写包名），
	// 因此由 checkIdentCollisions 在渲染前显式检查全部生成标识符。
	td := toolData{
		HandlerName: handlerNameOf(c),
		InputType:   inputTypeOf(c),
		Recv:        c.Recv,
	}
	td.ToolName = toolNameOf(c)
	td.DescriptionLit = strconv.Quote(normalizeDesc(c.Description, c.Detail))
	td.LabelsLit = labelsLit(c.Labels)

	callArgs := ctxArgs(c)
	for _, p := range c.Params {
		// 绑定到具体类型的参数（接口入参等）：input 字段类型用 mcp:bind 指定的具体类型，
		// 调用时直接把该值传给原（可能是接口的）形参。绑定类型所在的外部包由 mcp:import 声明。
		var goType string
		if p.BindType != "" {
			goType = p.BindType
		} else {
			goType = typeExpr(p.Type, srcPkgPath, imps)
		}
		td.InputFields = append(td.InputFields, fieldData{
			GoName:      exportName(p.Name),
			GoType:      goType,
			JSONName:    snakeCase(p.Name),
			Description: sanitizeJSONSchemaDoc(p.Doc),
			OmitEmpty:   p.Optional,
		})
		callArgs = append(callArgs, "in."+exportName(p.Name))
	}

	// input 中存在 interface{} 字段时，用 runtime.AnyInputSchema 显式生成
	// 半受限 schema，避免 SDK 默认反射产生无类型约束的空节点。
	for _, p := range c.Params {
		if p.BindType != "" {
			continue
		}
		if containsInterface(p.Type, map[string]bool{}) {
			td.InputSchemaFunc = "AnyInputSchema"
			break
		}
	}
	for _, p := range c.Params {
		if p.Optional {
			td.InputSchemaFunc = "InputSchema"
			break
		}
	}

	switch len(c.Returns) {
	case 0:
		td.OutputType = "any"
		td.OutputZero = "nil"
		td.OutputExpr = "nil"
		td.CallExpr = fmt.Sprintf("%s(%s)", callExpr(c), strings.Join(callArgs, ", "))
	case 1:
		if isErrorType(c.Returns[0].Type) {
			td.OutputType = "any"
			td.OutputZero = "nil"
			td.OutputExpr = "nil"
			td.HasError = true
			td.CallExpr = fmt.Sprintf("callErr := %s(%s)", callExpr(c), strings.Join(callArgs, ", "))
		} else {
			// MCP 规范：structuredContent 必须是 JSON object。会编码成 object 的返回值
			// 直接下发，其余包成 {"result": ...}，见 setSingleOutput。
			//
			// OutputType 用 any（而非 map[string]any）：避免 SDK 派生 outputSchema。
			// 一旦声明 outputSchema，严格客户端会要求每次结果都带合规 structuredContent，
			// 在错误路径 / 空结果时直接校验报错。用 any 则不下发 outputSchema，
			// 成功时仍照常填充 structuredContent，对空结果天然宽容。
			// 返回字段的含义改由 runtime.OutputDesc 追加到 description（见 OutputShape）。
			td.OutputType = "any"
			td.OutputZero = "nil"
			td.setSingleOutput(c.Returns[0].Type, srcPkgPath, imps)
			td.CallExpr = fmt.Sprintf("out := %s(%s)", callExpr(c), strings.Join(callArgs, ", "))
		}
	case 2:
		if isErrorType(c.Returns[1].Type) {
			td.OutputType = "any"
			td.OutputZero = "nil"
			td.setSingleOutput(c.Returns[0].Type, srcPkgPath, imps)
			td.HasError = true
			td.CallExpr = fmt.Sprintf("out, callErr := %s(%s)", callExpr(c), strings.Join(callArgs, ", "))
		} else {
			// 两个非 error 返回值：按返回变量名打包成 map。
			td.buildMultiReturn(c, srcPkgPath, imps)
		}
	default:
		// >2 返回值：按返回变量名打包成 map，末位若为 error 单独处理。
		td.buildMultiReturn(c, srcPkgPath, imps)
	}
	// 解析期已保证 text 输出的工具必有非 error 返回值（ValueExpr 非空）。
	td.TextOutput = c.Output == "text"
	// text 模式发送的是 ValueExpr 的 JSON，不包 {"result":...}：
	//   - 单值返回 (T) / (T, error)：ValueExpr 是裸 out，实际形状即 T 本身，
	//     需覆盖 setSingleOutput 为结构化模式设的包装形状；
	//   - 多值返回 (T, U...)：ValueExpr 已是 map，buildMultiReturn 设的形状即实际形状，不覆盖。
	if td.TextOutput && isSingleValueReturn(c.Returns) {
		if hasUnexportedNamed(c.Returns[0].Type) {
			td.OutputShape = "" // 未导出命名类型无法从生成包引用，跳过。
		} else {
			td.OutputShape = typeExpr(c.Returns[0].Type, srcPkgPath, imps)
		}
	}
	return td, nil
}

// setSingleOutput 设置单个返回值 out 的输出表达式。结构化模式下按静态类型决定形状，
// 同一工具的 structuredContent 形状不随数据变化：
//   - 会编码成 JSON object 的类型（struct、*struct、map，且没有自定义 JSON/Text 编码）
//     直接下发；*struct / map 为 nil 时先归一为零值 / 空 map；
//   - 其余（切片、数组、基本类型、interface、自定义编码的类型如 time.Time）包成 {"result": out}。
func (td *toolData) setSingleOutput(t types.Type, srcPkgPath string, imps map[string]struct{}) {
	te := typeExpr(t, srcPkgPath, imps)
	td.ValueExpr = "out"
	// 默认包成 {"result": out}；会编码成 JSON object 的类型（下方 direct 置 true）直出。
	td.OutputExpr = `map[string]any{"result": out}`
	direct := false
	if !hasCustomJSON(t) {
		switch u := t.Underlying().(type) {
		case *types.Struct:
			direct = true
		case *types.Map:
			direct = true
			td.NilZero = te + "{}"
		case *types.Pointer:
			elem := u.Elem()
			if _, ok := elem.Underlying().(*types.Struct); ok && !hasCustomJSON(elem) {
				direct = true
				td.NilZero = typeExpr(elem, srcPkgPath, imps) + "{}"
			}
		}
	}
	if direct {
		td.OutputExpr = "out"
	}
	// OutputShape 按静态类型决定（不再事后按 OutputExpr 字符串反推）：
	//   - direct 直出：形状即返回类型本身；
	//   - 标量包装（{"result": 基本类型}）：不可能带字段说明，OutputDesc 恒空，留空不生成；
	//   - 其余包装（切片 / 数组 / interface / 自定义编码）：内部可能含 jsonschema 说明，记包装形状。
	// 未导出命名类型无法从生成包引用，一律跳过（见 hasUnexportedNamed）。
	switch {
	case hasUnexportedNamed(t):
		// 跳过：保持改动前的可编译性，只是不追加返回字段说明。
	case direct:
		td.OutputShape = te
	case isScalarType(t):
		// 跳过。
	default:
		td.OutputShape = "struct{ R0 " + te + " `json:\"result\"` }"
	}
}

// hasCustomJSON 报告类型是否自定义了 JSON 编码（MarshalJSON / MarshalText）。
// 非指针类型按 *T 的方法集判断（包含值与指针接收者的方法、以及嵌入字段提升的方法），
// 宁可多判为「自定义」而退回包装，也不把可能编码成非 object 的值直接下发。
func hasCustomJSON(t types.Type) bool {
	mt := t
	if _, isPtr := t.Underlying().(*types.Pointer); !isPtr {
		mt = types.NewPointer(t)
	}
	ms := types.NewMethodSet(mt)
	return ms.Lookup(nil, "MarshalJSON") != nil || ms.Lookup(nil, "MarshalText") != nil
}

// labelsLit 把 labels 渲染成 Go map 字面量，key 按字典序保证生成结果稳定。
func labelsLit(labels map[string]string) string {
	if len(labels) == 0 {
		return "nil"
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%q: %q", k, labels[k]))
	}
	return "map[string]string{" + strings.Join(parts, ", ") + "}"
}

// buildMultiReturn 把多个返回值（可能末位是 error）打包成 map[string]any。
func (td *toolData) buildMultiReturn(c Candidate, srcPkgPath string, imps map[string]struct{}) {
	n := len(c.Returns)
	hasErr := n > 0 && isErrorType(c.Returns[n-1].Type)
	valCount := n
	if hasErr {
		valCount = n - 1
	}
	var lhs []string
	var entries []string
	var shapeFields []string // 与 entries 同 key，供 OutputDesc 推导形状
	unexported := false      // 任一返回类型未导出，整个形状都无法从生成包引用
	for i := 0; i < valCount; i++ {
		v := fmt.Sprintf("r%d", i)
		lhs = append(lhs, v)
		key := snakeCase(c.Returns[i].Name)
		if key == "" || key == "_" {
			key = fmt.Sprintf("result%d", i)
		}
		entries = append(entries, fmt.Sprintf("%q: %s", key, v))
		shapeFields = append(shapeFields, fmt.Sprintf("R%d %s `json:%q`", i, typeExpr(c.Returns[i].Type, srcPkgPath, imps), key))
		if hasUnexportedNamed(c.Returns[i].Type) {
			unexported = true
		}
	}
	// 未导出命名类型无法从生成包引用，跳过 OutputShape（见 hasUnexportedNamed）。
	if !unexported {
		td.OutputShape = "struct{ " + strings.Join(shapeFields, "; ") + " }"
	}
	if hasErr {
		lhs = append(lhs, "callErr")
		td.HasError = true
	}
	td.OutputType = "any"
	td.OutputZero = "nil"
	td.OutputExpr = "map[string]any{" + strings.Join(entries, ", ") + "}"
	td.ValueExpr = td.OutputExpr
	td.CallExpr = fmt.Sprintf("%s := %s(%s)", strings.Join(lhs, ", "), callExpr(c), strings.Join(callArgsOf(c), ", "))
}

// ctxArgs 返回调用实参的前缀：首位为 context.Context 的工具先传入请求 ctx。
func ctxArgs(c Candidate) []string {
	if c.HasCtx {
		return []string{"ctx"}
	}
	return nil
}

// callArgsOf 重建调用实参列表（与 buildToolData 中保持一致）。
func callArgsOf(c Candidate) []string {
	args := ctxArgs(c)
	for _, p := range c.Params {
		args = append(args, "in."+exportName(p.Name))
	}
	return args
}

// hasUnexportedNamed 报告 typeExpr(t) 是否会写出一个生成包无法引用的未导出命名类型。
// OutputShape 把类型表达式原样嵌入 runtime.OutputDesc[...]()，其中任一未导出命名类型
// （如同包的 src.thing）都会让生成代码编译失败。命中时调用方应跳过 OutputShape。
//
// 导出命名类型（如 time.Time、src.Thing）按名字引用即可，不再深入其底层字段；
// 复合类型（切片 / 数组 / 指针 / map / 匿名 struct）会被 typeExpr 原样展开，需递归检查元素。
func hasUnexportedNamed(t types.Type) bool {
	switch x := t.(type) {
	case *types.Named:
		if obj := x.Obj(); obj != nil && obj.Pkg() != nil && !obj.Exported() {
			return true
		}
		if ta := x.TypeArgs(); ta != nil {
			for i := 0; i < ta.Len(); i++ {
				if hasUnexportedNamed(ta.At(i)) {
					return true
				}
			}
		}
		return false
	case *types.Pointer:
		return hasUnexportedNamed(x.Elem())
	case *types.Slice:
		return hasUnexportedNamed(x.Elem())
	case *types.Array:
		return hasUnexportedNamed(x.Elem())
	case *types.Map:
		return hasUnexportedNamed(x.Key()) || hasUnexportedNamed(x.Elem())
	case *types.Struct:
		for i := 0; i < x.NumFields(); i++ {
			if hasUnexportedNamed(x.Field(i).Type()) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

// containsInterface 报告类型 t 中是否（递归）含有空 interface 字段。
// seen 防止命名类型自引用导致死循环。
func containsInterface(t types.Type, seen map[string]bool) bool {
	switch x := t.(type) {
	case *types.Interface:
		return x.NumMethods() == 0
	case *types.Pointer:
		return containsInterface(x.Elem(), seen)
	case *types.Slice:
		return containsInterface(x.Elem(), seen)
	case *types.Array:
		return containsInterface(x.Elem(), seen)
	case *types.Map:
		return containsInterface(x.Key(), seen) || containsInterface(x.Elem(), seen)
	case *types.Named:
		key := x.String()
		if seen[key] {
			return false
		}
		seen[key] = true
		return containsInterface(x.Underlying(), seen)
	case *types.Struct:
		for i := 0; i < x.NumFields(); i++ {
			if containsInterface(x.Field(i).Type(), seen) {
				return true
			}
		}
	}
	return false
}

// callExpr 返回被调函数表达式：包级函数调 src.<Name>；方法调工厂注入的实例 impl.<Name>
// （impl 恒为 *T，其方法集同时包含值接收者与指针接收者的方法）。
func callExpr(c Candidate) string {
	if c.Recv == "" {
		return "src." + c.Name
	}
	return "impl." + c.Name
}

func isErrorType(t types.Type) bool { return t.String() == "error" }

// isSingleValueReturn 报告返回列表是否只有一个可输出的非 error 值，即 (T) 或 (T, error)。
func isSingleValueReturn(returns []Result) bool {
	switch len(returns) {
	case 1:
		return !isErrorType(returns[0].Type)
	case 2:
		return !isErrorType(returns[0].Type) && isErrorType(returns[1].Type)
	default:
		return false
	}
}

// isScalarType 报告包成 {"result": out} 后其值是基本标量（bool / 数值 / 字符串）。
// 这类包装不可能带 jsonschema 字段说明，OutputDesc 恒为空，无需生成调用。
// 切片 / 数组 / interface / 自定义编码类型虽也走包装，但内部可能含说明，不算标量。
func isScalarType(t types.Type) bool {
	b, ok := t.Underlying().(*types.Basic)
	if !ok {
		return false
	}
	return b.Info()&(types.IsBoolean|types.IsNumeric|types.IsString) != 0
}

// normalizeDesc 把 godoc 的首句 + 余下正文整理成一行紧凑文本：
//   - 去除每行前后空白
//   - 把连续空行合并为一次段落分隔（用 " | "），普通换行变成空格
//   - 折叠多余空白
//
// 这样工具描述传给 MCP 客户端时不会再出现多重 \n\n，肉眼也更易读。
func normalizeDesc(head, body string) string {
	parts := []string{strings.TrimSpace(head)}
	// 把 body 按空行切成段落，每段内的换行替换成空格。
	for _, para := range strings.Split(body, "\n\n") {
		var lines []string
		for _, ln := range strings.Split(para, "\n") {
			if ln = strings.TrimSpace(ln); ln != "" {
				lines = append(lines, ln)
			}
		}
		if len(lines) > 0 {
			parts = append(parts, strings.Join(lines, " "))
		}
	}
	out := strings.Join(filterEmpty(parts), " | ")
	return strings.Join(strings.Fields(out), " ")
}

func filterEmpty(ss []string) []string {
	out := ss[:0]
	for _, s := range ss {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// jsonschemaDisallowedPrefix 与 jsonschema-go 内部规则一致：禁止 tag 描述以
// "WORD=" 开头（WORD 为一段非空白字符），该前缀被库保留用于未来扩展。
// 参见 github.com/google/jsonschema-go/jsonschema/infer.go 的 disallowedPrefixRegexp。
var jsonschemaDisallowedPrefix = regexp.MustCompile(`^[^ \t\n]*=`)

// sanitizeJSONSchemaDoc 处理用于 `jsonschema:"..."` struct tag 的描述：
//   - 反引号在 raw string struct tag 中无法转义，替换为单引号。
//   - 双引号会破坏 tag 边界，替换为单引号。
//   - jsonschema 解析器禁止描述以 `WORD=` 开头（会被当作未知选项）；仅在命中
//     该前缀时于首部补一个空格规避，正文中的 `=`（如 label selector 语法
//     `key=value,key2!=v2`）原样保留，不再被误伤成 `:`。
func sanitizeJSONSchemaDoc(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "`", "'")
	s = strings.ReplaceAll(s, `"`, "'")
	if jsonschemaDisallowedPrefix.MatchString(s) {
		s = " " + s
	}
	return s
}

// typeExpr 渲染类型 t 在生成文件中的类型表达式：
//   - 源包（生成 wrapper 的目标函数所在包）用 "src" 别名；
//   - 其他外部包用其包名，并把该包的 import path 记录进 imps（供生成 import 块）；
//   - 内置类型（string/int/...）原样输出。
//
// 通过 go/types 的 Qualifier 实现，对任意工程/包路径通用，不含任何硬编码前缀。
func typeExpr(t types.Type, srcPkgPath string, imps map[string]struct{}) string {
	return types.TypeString(t, func(p *types.Package) string {
		if p == nil {
			return ""
		}
		if p.Path() == srcPkgPath {
			return "src"
		}
		imps[p.Path()] = struct{}{}
		return p.Name()
	})
}

// pkgInfo 是 all_gen.go 渲染所需的单个源包信息。
type pkgInfo struct {
	RegisterName, PkgPath, PkgName string
	Recvs                          []string            // 方法工具用到的接收者类型名（已排序）
	RecvTools                      map[string][]string // 接收者 -> 依赖它的工具名（源码顺序）
}

// newPkgInfo 由一个包的候选工具构造 pkgInfo。
func newPkgInfo(cands []Candidate) pkgInfo {
	return pkgInfo{
		RegisterName: registerNameOf(cands[0].PkgName),
		PkgPath:      cands[0].Pkg,
		PkgName:      cands[0].PkgName,
		Recvs:        packageRecvs(cands),
		RecvTools:    recvTools(cands),
	}
}

type implField struct {
	Name, Alias, Type string
	Msg               string // nil 报错文案的 Go 字符串字面量（strconv.Quote，不当作格式串）
}

type implPkg struct {
	RegisterName string
	Args         string // 追加在 (s, opts 之后的实参，形如 ", impls.X_Y"
}

type allData struct {
	Packages []string // 函数-only 模式：各包的 Register_ 函数名
	HasImpls bool
	Imports  []struct{ Alias, Path string }
	Fields   []implField
	ImplPkgs []implPkg
}

// renderAll 渲染 all_gen.go：任一包含方法工具则生成 Impls + NewRegistrar，
// 否则生成 RegisterAll（与旧输出逐字节一致）。
func renderAll(outDir string, pkgs []pkgInfo) error {
	tmpl, err := template.ParseFS(tmplFS, "tmpl/all.go.tmpl")
	if err != nil {
		return err
	}
	var d allData
	for _, p := range pkgs {
		d.Packages = append(d.Packages, p.RegisterName)
		if len(p.Recvs) > 0 {
			d.HasImpls = true
		}
	}
	if d.HasImpls {
		for _, p := range pkgs {
			ip := implPkg{RegisterName: p.RegisterName}
			if len(p.Recvs) > 0 {
				alias := "src_" + p.PkgName // 避免与 fmt/runtime/mcp 等冲突
				d.Imports = append(d.Imports, struct{ Alias, Path string }{alias, p.PkgPath})
				for _, r := range p.Recvs {
					name := implFieldOf(p.PkgName, r)
					d.Fields = append(d.Fields, implField{
						Name: name, Type: "*" + alias + "." + r,
						Msg: strconv.Quote("tools.Impls." + name + " 为 nil：工具 " + strings.Join(p.RecvTools[r], ", ") + " 需要它"),
					})
					ip.Args += ", impls." + name
				}
			}
			d.ImplPkgs = append(d.ImplPkgs, ip)
		}
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, d); err != nil {
		return err
	}
	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(outDir, "all_gen.go"), formatted, 0o644)
}
