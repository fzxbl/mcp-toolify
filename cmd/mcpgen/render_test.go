package main

import (
	"bytes"
	"go/format"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestRender_Simple(t *testing.T) {
	tmp := t.TempDir()
	cands, err := parseCandidates("./testdata/case_simple")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if err := renderPackage(tmp, cands); err != nil {
		t.Fatalf("render: %v", err)
	}
	files, _ := filepath.Glob(filepath.Join(tmp, "*_gen.go"))
	if len(files) != 1 {
		t.Fatalf("want 1 file, got %v", files)
	}
	data, _ := os.ReadFile(files[0])
	out := string(data)
	for _, want := range []string{
		"DO NOT EDIT",
		`"case_simple__get_thing",`,
		`type Case_simpleGetThingInput struct`,
		`Verbose bool`,
		// 成功路径直接返回 structured 结果（spill 已移出基座，改由插件承接）
		`return nil, map[string]any{"result": out}, nil`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestRender_Iface(t *testing.T) {
	tmp := t.TempDir()
	cands, err := parseCandidates("./testdata/case_iface")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if err := renderPackage(tmp, cands); err != nil {
		t.Fatalf("render: %v", err)
	}
	files, _ := filepath.Glob(filepath.Join(tmp, "*_gen.go"))
	if len(files) != 1 {
		t.Fatalf("want 1 file, got %v", files)
	}
	data, _ := os.ReadFile(files[0])
	out := string(data)
	for _, want := range []string{
		// interface{} 入参触发显式半受限 schema
		"runtime.AnyInputSchema[Case_ifaceApplyPatchInput]()",
		// 显式 bind 把 label 字段类型替换为具体类型
		"Label src.Label",
		// 多返回打包成 map，按返回变量名做 key
		`"total": r0`,
		`"ready": r1`,
		// 多返回值：直接返回按返回变量名打包的 map
		`return nil, map[string]any{"total": r0, "ready": r1}, nil`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	// Stat 无 error，不应生成 callErr 分支
	if strings.Contains(out, "func handle_case_iface_Stat") {
		idx := strings.Index(out, "func handle_case_iface_Stat")
		seg := out[idx:]
		if end := strings.Index(seg[1:], "\nfunc "); end > 0 {
			seg = seg[:end]
		}
		if strings.Contains(seg, "callErr") {
			t.Errorf("Stat handler should not reference callErr:\n%s", seg)
		}
	}
}

func TestRender_Labels(t *testing.T) {
	tmp := t.TempDir()
	cands, err := parseCandidates("./testdata/case_risk")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if err := renderPackage(tmp, cands); err != nil {
		t.Fatalf("render: %v", err)
	}
	files, _ := filepath.Glob(filepath.Join(tmp, "*_gen.go"))
	data, _ := os.ReadFile(files[0])
	out := string(data)
	for _, want := range []string{
		// labels 按 key 字典序渲染（testdata 里刻意按非字典序书写），保证生成结果稳定
		`opts.Allow("case_risk", map[string]string{"capability": "write", "owner": "core", "risk": "high"})`,
		`"case_risk", map[string]string{"capability": "write", "owner": "core", "risk": "high"})`,
		// 无 mcp:labels 的工具渲染成 nil
		`opts.Allow("case_risk", nil)`,
		`"case_risk", nil)`,
		// 加到 server 与登记 labels 走同一个入口，不再分两步
		`runtime.AddTool(s, &mcp.Tool{`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	// risk / capability 不再是基座一等公民，生成代码不得再引用旧元数据 API
	for _, unwanted := range []string{"RegisterMeta", "runtime.RiskHigh", "runtime.ReadWrite", "MaybeSpill",
		"mcp.AddTool(", "RegisterTool", "func register_"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("generated code should not reference %q:\n%s", unwanted, out)
		}
	}
}

// TestLabelsLit 直接锁 labelsLit 的输出：key 必须字典序（map 迭代随机，故重复多次），
// 且值必须走 %q 转义——生成代码能否编译全靠这一点。
func TestLabelsLit(t *testing.T) {
	// 逆字典序构造，确保「按插入顺序输出」会立刻变红。
	for i := 0; i < 20; i++ {
		got := labelsLit(map[string]string{"zzz": "1", "mmm": "3", "aaa": "2"})
		want := `map[string]string{"aaa": "2", "mmm": "3", "zzz": "1"}`
		if got != want {
			t.Fatalf("iteration %d: labelsLit = %s, want %s", i, got, want)
		}
	}
	if got := labelsLit(nil); got != "nil" {
		t.Errorf("labelsLit(nil) = %s, want nil", got)
	}

	// 含引号 / 反斜杠的值必须被转义成合法 Go 源码。
	lit := labelsLit(map[string]string{"desc": `a "quoted" \ back`})
	src := "package p\n\nvar x = " + lit + "\n"
	if _, err := format.Source([]byte(src)); err != nil {
		t.Errorf("labelsLit output is not valid Go: %v\n%s", err, src)
	}
}

// TestRender_FunctionOnlyOutputUnchanged 只有包级函数的包，生成产物必须与
// golden 逐字节一致（golden 由 ctx/方法支持之前的生成器产出，之后仅追加了
// Description 上的 runtime.OutputDesc 调用）。
func TestRender_FunctionOnlyOutputUnchanged(t *testing.T) {
	tmp := t.TempDir()
	cands, err := parseCandidates("./testdata/case_simple")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if err := renderPackage(tmp, cands); err != nil {
		t.Fatalf("render: %v", err)
	}
	if err := renderAll(tmp, []pkgInfo{newPkgInfo(cands)}); err != nil {
		t.Fatalf("renderAll: %v", err)
	}
	for gen, golden := range map[string]string{
		"case_simple_gen.go": "case_simple_gen.go.golden",
		"all_gen.go":         "all_gen.go.golden",
	} {
		got, err := os.ReadFile(filepath.Join(tmp, gen))
		if err != nil {
			t.Fatalf("read %s: %v", gen, err)
		}
		want, err := os.ReadFile(filepath.Join("testdata", "golden", golden))
		if err != nil {
			t.Fatalf("read golden %s: %v", golden, err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s 与 golden 不一致（函数-only 输出必须逐字节不变）\n--- got ---\n%s\n--- want ---\n%s", gen, got, want)
		}
	}
}

func TestRender_Ctx(t *testing.T) {
	tmp := t.TempDir()
	cands, err := parseCandidates("./testdata/case_ctx")
	if err != nil {
		t.Fatal(err)
	}
	if err := renderPackage(tmp, cands); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(tmp, "*_gen.go"))
	data, _ := os.ReadFile(files[0])
	out := string(data)
	for _, want := range []string{
		"src.Lookup(ctx, in.Id)",
		"src.Ping(ctx)",
		"src.Pair(ctx, in.X)",
		"src.Blank(ctx, in.Y)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Ctx ") {
		t.Errorf("input 结构体不应含 Ctx 字段:\n%s", out)
	}
}

func TestRender_Method(t *testing.T) {
	tmp := t.TempDir()
	cands, err := parseCandidates("./testdata/case_method")
	if err != nil {
		t.Fatal(err)
	}
	if err := renderPackage(tmp, cands); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(tmp, "*_gen.go"))
	data, _ := os.ReadFile(files[0])
	out := string(data)
	for _, want := range []string{
		"func handle_case_method_Orders_Get(impl *src.Orders)",
		"impl.Get(ctx, in.Id)",
		"func Register_Case_method(s *mcp.Server, opts runtime.RegisterOptions, implCounter *src.Counter, implOrders *src.Orders, implUsers *src.Users)",
		"handle_case_method_Orders_Get(implOrders)",
		"type Case_method_Orders_GetInput struct",
		"type Case_methodOrdersGetInput struct", // 包级函数 OrdersGet，不得与方法撞名
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "(0).") {
		t.Errorf("不应再生成 T(0).Method 调用:\n%s", out)
	}
}

func TestPackageRecvs(t *testing.T) {
	cands, err := parseCandidates("./testdata/case_method")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(packageRecvs(cands), ","), "Counter,Orders,Users"; got != want {
		t.Errorf("packageRecvs = %q, want %q", got, want)
	}
	rt := recvTools(cands)
	if got, want := strings.Join(rt["Orders"], ","), "case_method__get,case_method__orders_list"; got != want {
		t.Errorf("recvTools[Orders] = %q, want %q", got, want)
	}
	if _, ok := rt[""]; ok {
		t.Errorf("recvTools 不应包含包级函数")
	}
}

func TestRenderAll_Impls(t *testing.T) {
	var pkgs []pkgInfo
	for _, d := range []string{"./testdata/case_simple", "./testdata/case_method"} {
		cands, err := parseCandidates(d)
		if err != nil {
			t.Fatalf("parse %s: %v", d, err)
		}
		pkgs = append(pkgs, newPkgInfo(cands))
	}
	tmp := t.TempDir()
	if err := renderAll(tmp, pkgs); err != nil {
		t.Fatalf("renderAll: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(tmp, "all_gen.go"))
	if err != nil {
		t.Fatal(err)
	}
	// gofmt 会对齐字段，先折叠空白再断言。
	got := strings.Join(strings.Fields(string(b)), " ")
	for _, want := range []string{
		"Case_method_Orders *src_case_method.Orders",
		"func NewRegistrar(impls Impls) (runtime.Registrar, error)",
		"tools.Impls.Case_method_Orders 为 nil：工具 case_method__get, case_method__orders_list 需要它",
		`errors.New("tools.Impls.Case_method_Users 为 nil：工具 case_method__users_list%v 需要它")`,
		"Register_Case_simple(s, opts)",
		"Register_Case_method(s, opts, impls.Case_method_Counter, impls.Case_method_Orders, impls.Case_method_Users)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("all_gen.go 缺少 %q\n%s", want, got)
		}
	}
	if strings.Contains(got, "func RegisterAll") {
		t.Errorf("含方法工具时不应生成 RegisterAll\n%s", got)
	}
}

// 可选参数：字段带 omitempty（jsonschema-go 据此排除出 required），并用
// runtime.InputSchema 让可选字段接受 null；必填字段 tag 不变。
func TestRender_Optional(t *testing.T) {
	tmp := t.TempDir()
	cands, err := parseCandidates("./testdata/case_optional")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if err := renderPackage(tmp, cands); err != nil {
		t.Fatalf("render: %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(tmp, "case_optional_gen.go"))
	out := string(data)
	for _, want := range []string{
		"`json:\"query\" jsonschema:\"关键词\"`",
		"`json:\"limit,omitempty\" jsonschema:\"返回条数，默认 10\"`",
		"`json:\"from,omitempty\" jsonschema:\"起始日期\"`",
		"`json:\"cats,omitempty\" jsonschema:\"分类过滤\"`",
		"`json:\"strict\" jsonschema:\"是否严格匹配\"`",
		"InputSchema: runtime.InputSchema[Case_optionalSearchInput](),",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	// 无可选参数的工具不设置 InputSchema，生成结果与以前一致。
	if strings.Contains(out, "InputSchema[Case_optionalPlainInput]") {
		t.Errorf("Plain should not set InputSchema:\n%s", out)
	}
}

// mcp:output=text：返回值经 runtime.ToolJSONText 输出为纯文本，不再包 {"result": ...}。
func TestRender_OutputText(t *testing.T) {
	tmp := t.TempDir()
	cands, err := parseCandidates("./testdata/case_output_text")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if err := renderPackage(tmp, cands); err != nil {
		t.Fatalf("render: %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(tmp, "case_output_text_gen.go"))
	out := string(data)
	handler := func(name string) string {
		i := strings.Index(out, "func handle_case_output_text_"+name+"(")
		if i < 0 {
			t.Fatalf("handler %s not found:\n%s", name, out)
		}
		rest := out[i:]
		if j := strings.Index(rest[1:], "\nfunc "); j >= 0 {
			rest = rest[:j+1]
		}
		return rest
	}
	for name, want := range map[string]string{
		"Status":     "return runtime.ToolJSONText(out), nil, nil",
		"Hello":      "return runtime.ToolJSONText(out), nil, nil",
		"Pair":       `return runtime.ToolJSONText(map[string]any{"a": r0, "b": r1}), nil, nil`,
		"Structured": `return nil, map[string]any{"result": out}, nil`,
	} {
		h := handler(name)
		if !strings.Contains(h, want) {
			t.Errorf("%s: missing %q in:\n%s", name, want, h)
		}
	}
	// 错误路径保持 ToolError。
	if !strings.Contains(handler("Status"), "return runtime.ToolError(callErr), nil, nil") {
		t.Errorf("Status: error path changed:\n%s", handler("Status"))
	}
}

// 默认结构化输出：会编码成 JSON object 的返回类型（struct / *struct / map，且无自定义编码）
// 直接作为 structuredContent；其余类型包 {"result": ...}；mcp:output=text 优先。
func TestRender_OutputObject(t *testing.T) {
	tmp := t.TempDir()
	cands, err := parseCandidates("./testdata/case_output_object")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if err := renderPackage(tmp, cands); err != nil {
		t.Fatalf("render: %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(tmp, "case_output_object_gen.go"))
	out := string(data)
	handler := func(name string) string {
		i := strings.Index(out, "func handle_case_output_object_"+name+"(")
		if i < 0 {
			t.Fatalf("handler %s not found:\n%s", name, out)
		}
		rest := out[i:]
		if j := strings.Index(rest[1:], "\nfunc "); j >= 0 {
			rest = rest[:j+1]
		}
		return rest
	}
	const wrapped = `return nil, map[string]any{"result": out}, nil`
	const direct = `return nil, out, nil`
	cases := []struct {
		name    string
		want    []string
		notWant []string
	}{
		{"Obj", []string{direct}, []string{wrapped}},
		{"ObjNoErr", []string{direct}, []string{wrapped}},
		{"Ptr", []string{"if out == nil {", "return nil, src.Thing{}, nil", direct}, []string{wrapped}},
		{"Map", []string{"if out == nil {", "return nil, map[string]int{}, nil", direct}, []string{wrapped}},
		{"List", []string{wrapped}, []string{direct}},
		{"Named", []string{wrapped}, []string{direct}},
		{"When", []string{wrapped}, []string{direct}},
		{"Cust", []string{wrapped}, []string{direct}},
		{"CustPtr", []string{wrapped}, []string{direct}},
		{"Any", []string{wrapped}, []string{direct}},
		{"Text", []string{"return runtime.ToolJSONText(out), nil, nil"}, []string{direct, wrapped}},
	}
	for _, c := range cases {
		h := handler(c.name)
		for _, w := range c.want {
			if !strings.Contains(h, w) {
				t.Errorf("%s: missing %q in:\n%s", c.name, w, h)
			}
		}
		for _, nw := range c.notWant {
			if strings.Contains(h, nw) {
				t.Errorf("%s: unexpected %q in:\n%s", c.name, nw, h)
			}
		}
	}
}

// renderGen 解析 testdata 下的包并渲染，返回生成文件内容。
func renderGen(t *testing.T, dir string) string {
	t.Helper()
	tmp := t.TempDir()
	cands, err := parseCandidates("./testdata/" + dir)
	if err != nil {
		t.Fatalf("parse %s: %v", dir, err)
	}
	if err := renderPackage(tmp, cands); err != nil {
		t.Fatalf("render %s: %v", dir, err)
	}
	data, err := os.ReadFile(filepath.Join(tmp, dir+"_gen.go"))
	if err != nil {
		t.Fatalf("read gen %s: %v", dir, err)
	}
	return string(data)
}

// descLine 返回生成代码中工具 tool 的 mcp.Tool 字面量（从 Name 到 handler 参数之前），
// 匿名 struct 形状会被 gofmt 拆成多行，因此按区段而非单行取。
func descLine(t *testing.T, out, tool string) string {
	t.Helper()
	m := regexp.MustCompile(`Name:\s+"` + regexp.QuoteMeta(tool) + `",`).FindStringIndex(out)
	if m == nil {
		t.Fatalf("tool %s not found:\n%s", tool, out)
	}
	rest := out[m[0]:]
	if j := strings.Index(rest, "}, handle_"); j >= 0 {
		rest = rest[:j]
	}
	if !strings.Contains(rest, "Description:") {
		t.Fatalf("tool %s: no Description in %q", tool, rest)
	}
	return rest
}

// TestRender_OutputDescShape 返回字段说明：Description 追加 runtime.OutputDesc[形状类型]()，
// 形状类型与 handler 实际输出的 JSON 同形。
func TestRender_OutputDescShape(t *testing.T) {
	obj := renderGen(t, "case_output_object")
	cases := []struct {
		tool string
		want []string
	}{
		{"case_output_object__obj", []string{"+ runtime.OutputDesc[src.Thing]()"}},
		{"case_output_object__obj_no_err", []string{"+ runtime.OutputDesc[src.Thing]()"}},
		{"case_output_object__ptr", []string{"+ runtime.OutputDesc[*src.Thing]()"}},
		{"case_output_object__map", []string{"+ runtime.OutputDesc[map[string]int]()"}},
		{"case_output_object__list", []string{"runtime.OutputDesc[struct {", "[]src.Thing", "`json:\"result\"`"}},
		{"case_output_object__when", []string{"runtime.OutputDesc[struct {", "time.Time", "`json:\"result\"`"}},
		{"case_output_object__text", []string{"+ runtime.OutputDesc[src.Thing]()"}},
	}
	for _, c := range cases {
		line := descLine(t, obj, c.tool)
		for _, w := range c.want {
			if !strings.Contains(line, w) {
				t.Errorf("%s: Description 行缺少 %q\n%s", c.tool, w, line)
			}
		}
	}
	if !strings.Contains(obj, "\t\"time\"\n") {
		t.Errorf("case_output_object 生成文件缺少 time import")
	}

	// 标量包装（{"result": string}）不可能带字段说明，OutputDesc 恒空，不应生成调用。
	simple := descLine(t, renderGen(t, "case_simple"), "case_simple__get_thing")
	if strings.Contains(simple, "OutputDesc") {
		t.Errorf("get_thing: 标量包装不应生成 OutputDesc\n%s", simple)
	}

	pair := descLine(t, renderGen(t, "case_ctx"), "case_ctx__pair")
	for _, w := range []string{"runtime.OutputDesc[struct {", "`json:\"a\"`", "`json:\"b\"`"} {
		if !strings.Contains(pair, w) {
			t.Errorf("pair: Description 行缺少 %q\n%s", w, pair)
		}
	}

	if ml := renderGen(t, "case_multiline"); strings.Contains(ml, "OutputDesc") {
		t.Errorf("仅返回 error 的工具不应生成 OutputDesc:\n%s", ml)
	}

	// text + 恰好两个非 error 返回值：OutputDesc 形状必须是实际输出的 map
	// （含两个 key），不能被覆盖成只有第一个返回值的类型。
	duo := descLine(t, renderGen(t, "case_output_text"), "case_output_text__duo")
	for _, w := range []string{"runtime.OutputDesc[struct {", "`json:\"p\"`", "`json:\"extra\"`"} {
		if !strings.Contains(duo, w) {
			t.Errorf("duo: Description 行缺少 %q\n%s", w, duo)
		}
	}

	// 返回未导出类型的工具：OutputShape 无法从生成包引用该类型，一律跳过，
	// 既不生成 OutputDesc，也不把 src.<未导出> 写进生成代码（否则无法编译）。
	unexp := renderGen(t, "case_output_unexported")
	if strings.Contains(unexp, "OutputDesc") {
		t.Errorf("返回未导出类型的工具不应生成 OutputDesc:\n%s", unexp)
	}
}
