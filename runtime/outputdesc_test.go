package runtime

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"
)

// 渲染类用例都在开关打开时验证；开关本身见 outputdesc_switch_test.go。
func enableOutputDesc(t *testing.T) {
	t.Helper()
	SetOutputDescEnabled(true)
	t.Cleanup(func() { SetOutputDescEnabled(false) })
}

type odThing struct {
	Name string `json:"name" jsonschema:"资源名"`
	N    int    `json:"n"`
	Opt  string `json:"opt,omitempty"`
}

type odBase struct {
	ID string `json:"id" jsonschema:"主键"`
}

type odEmbed struct {
	odBase
	At time.Time `json:"at"`
}

type odNode struct {
	Name string    `json:"name" jsonschema:"x"`
	Kids []*odNode `json:"kids"`
}

type odDeep struct {
	L2 struct {
		L3 struct {
			L4 struct {
				X int `json:"x"`
			} `json:"l4"`
		} `json:"l3"`
	} `json:"l2" jsonschema:"二层"`
}

func TestOutputDesc_Struct(t *testing.T) {
	enableOutputDesc(t)
	got := OutputDesc[odThing]()
	want := " | 返回: {name: string 资源名; n: integer; opt?: string}"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestOutputDesc_NoDescEmpty(t *testing.T) {
	enableOutputDesc(t)
	if got := OutputDesc[struct {
		A int `json:"a"`
	}](); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}

func TestOutputDesc_EmbedAndTime(t *testing.T) {
	enableOutputDesc(t)
	want := " | 返回: {id: string 主键; at: string}"
	if got := OutputDesc[odEmbed](); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestOutputDesc_WrapSliceAndMap(t *testing.T) {
	enableOutputDesc(t)
	got := OutputDesc[struct {
		Result []odThing `json:"result"`
	}]()
	want := " | 返回: {result: [{name: string 资源名; n: integer; opt?: string}]}"
	if got != want {
		t.Fatalf("slice: got %q want %q", got, want)
	}
	got = OutputDesc[struct {
		M map[string]odThing `json:"m" jsonschema:"表"`
	}]()
	want = " | 返回: {m: {*: {name: string 资源名; n: integer; opt?: string}} 表}"
	if got != want {
		t.Fatalf("map: got %q want %q", got, want)
	}
}

func TestOutputDesc_Any(t *testing.T) {
	enableOutputDesc(t)
	want := " | 返回: {v: any 任意}"
	if got := OutputDesc[struct {
		V any `json:"v" jsonschema:"任意"`
	}](); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

// 不再按深度截断：正常类型逐层展开到底（递归类型由 jsonschema-go 报 cycle，走不到渲染）。
func TestOutputDesc_Depth(t *testing.T) {
	enableOutputDesc(t)
	want := " | 返回: {l2: {l3: {l4: {x: integer}}} 二层}"
	if got := OutputDesc[odDeep](); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestOutputDesc_CycleEmpty(t *testing.T) {
	enableOutputDesc(t)
	if got := OutputDesc[odNode](); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}

// 默认不截断：再长也原样返回。
func TestOutputDesc_NoTruncateByDefault(t *testing.T) {
	s := &jsonschema.Schema{Type: "object", Properties: map[string]*jsonschema.Schema{
		"a": {Type: "string", Description: strings.Repeat("长", 2000)},
	}}
	got := renderOutputDesc(s)
	if strings.HasSuffix(got, "…") || utf8.RuneCountInString(got) < 2000 {
		t.Fatalf("truncated by default: runes=%d", utf8.RuneCountInString(got))
	}
}

// 宿主设了上限时截断（按 rune、不切断 UTF-8），并打一条 Warn 说明被截断。
func TestOutputDesc_MaxRunesConfigured(t *testing.T) {
	enableOutputDesc(t)
	logs := captureLogs(t)
	SetOutputDescMaxRunes(100)
	t.Cleanup(func() { SetOutputDescMaxRunes(0) })
	got := OutputDesc[struct {
		A string `json:"a" jsonschema:"长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长"`
	}]()
	if !utf8.ValidString(got) || utf8.RuneCountInString(got) != 100 || !strings.HasSuffix(got, "…") {
		t.Fatalf("bad truncation: valid=%v runes=%d", utf8.ValidString(got), utf8.RuneCountInString(got))
	}
	if !logs.has(slog.LevelWarn, "截断") {
		t.Fatalf("want a warn about truncation, got %v", logs.lines())
	}
}

// 推导失败（tag 以 WORD= 开头）时返回 ""，并打 Warn——不再静默消失。
func TestOutputDesc_InferFailWarns(t *testing.T) {
	enableOutputDesc(t)
	logs := captureLogs(t)
	got := OutputDesc[struct {
		A string `json:"a" jsonschema:"1=无丢包"`
	}]()
	if got != "" {
		t.Fatalf("got %q, want empty", got)
	}
	if !logs.has(slog.LevelWarn, "推导") || !logs.has(slog.LevelWarn, "WORD=") {
		t.Fatalf("want a warn with the jsonschema error, got %v", logs.lines())
	}
}

type odTP struct {
	Unix int64  `json:"unix" jsonschema:"秒"`
	Time string `json:"time"`
}

type odPeriod struct {
	Start odTP `json:"start"`
	End   odTP `json:"end"`
}

type odShared struct {
	A  odPeriod   `json:"a" jsonschema:"甲"`
	B  []odPeriod `json:"b"`
	At odTP       `json:"at" jsonschema:"时刻"`
	Z  odThing    `json:"z"`
}

// 出现两次及以上的具名 struct 只展开一次：引用处写类型名，定义附在末尾「其中」段，按首次出现顺序。
// 只出现一次的（odThing）照常内联。
func TestOutputDesc_SharedTypesDefinedOnce(t *testing.T) {
	enableOutputDesc(t)
	want := " | 返回: {a: odPeriod 甲; b: [odPeriod]; at: odTP 时刻; z: {name: string 资源名; n: integer; opt?: string}}" +
		" | 其中 odPeriod: {start: odTP; end: odTP}; odTP: {unix: integer 秒; time: string}"
	if got := OutputDesc[odShared](); got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}

type odSameA struct {
	X int `json:"x" jsonschema:"x"`
}
type odSameB struct {
	X int `json:"x" jsonschema:"x"`
}

// 结构相同的不同具名类型按 reflect.Type 区分：odSameA 引用两次成为共享类型，odSameB 只引用一次照常内联。
func TestOutputDesc_SameShapeDifferentTypes(t *testing.T) {
	enableOutputDesc(t)
	got := OutputDesc[struct {
		A odSameA `json:"a"`
		B odSameB `json:"b"`
		C odSameA `json:"c"`
	}]()
	want := " | 返回: {a: odSameA; b: {x: integer x}; c: odSameA} | 其中 odSameA: {x: integer x}"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

// 指针字段（*T，schema 为 null|object 联合）同样识别为共享类型。
func TestOutputDesc_SharedViaPointer(t *testing.T) {
	enableOutputDesc(t)
	got := OutputDesc[struct {
		A *odTP `json:"a,omitempty"`
		B odTP  `json:"b" jsonschema:"乙"`
	}]()
	want := " | 返回: {a?: odTP; b: odTP 乙} | 其中 odTP: {unix: integer 秒; time: string}"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

// 测试用 Logger：收集日志行。
type capLogger struct {
	mu   sync.Mutex
	recs []capRec
}
type capRec struct {
	level slog.Level
	msg   string
}

func (c *capLogger) Log(_ context.Context, level slog.Level, msg string, _ ...any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.recs = append(c.recs, capRec{level, msg})
}
func (c *capLogger) has(level slog.Level, part string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range c.recs {
		if r.level == level && strings.Contains(r.msg, part) {
			return true
		}
	}
	return false
}
func (c *capLogger) lines() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, r := range c.recs {
		out = append(out, r.level.String()+" "+r.msg)
	}
	return out
}

func captureLogs(t *testing.T) *capLogger {
	t.Helper()
	l := &capLogger{}
	SetLogger(l)
	t.Cleanup(func() { SetLogger(nil) })
	return l
}

// TestTruncateRunes_NonPositive max <= 0 时返回 ""，不得 panic（runes[:max-1] 越界）。
func TestTruncateRunes_NonPositive(t *testing.T) {
	for _, max := range []int{0, -1} {
		if got := truncateRunes("长长长", max); got != "" {
			t.Errorf("truncateRunes(_, %d) = %q, want empty", max, got)
		}
	}
}

// Config.OutputDescMaxRunes 经 NewRegistry 生效；New 之后注册的工具都按它截断。
func TestConfigOutputDescMaxRunes(t *testing.T) {
	enableOutputDesc(t)
	t.Cleanup(func() { SetOutputDescMaxRunes(0) })
	NewRegistry(Config{OutputDescMaxRunes: 50})
	got := OutputDesc[struct {
		A string `json:"a" jsonschema:"长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长"`
	}]()
	if utf8.RuneCountInString(got) != 50 {
		t.Fatalf("runes = %d, want 50", utf8.RuneCountInString(got))
	}
	NewRegistry(Config{})
	if got := OutputDesc[odThing](); strings.HasSuffix(got, "…") {
		t.Fatalf("zero config should not truncate: %q", got)
	}
}

type odStats struct {
	Avg float64 `json:"avg" jsonschema:"均值"`
}
type odDir struct {
	odStats
	Points int `json:"points"`
}

// 内嵌（匿名）字段的字段会提升到外层，不是一处「引用」：既不计入共享次数，也不能经 TypeSchemas 覆盖
// （jsonschema-go 对内嵌覆盖只接受 Type/Properties）。odStats 被内嵌两次、直接引用一次，
// 只按直接引用计，不成为共享类型；推导不能失败。
func TestOutputDesc_EmbeddedNotShared(t *testing.T) {
	enableOutputDesc(t)
	got := OutputDesc[struct {
		In  odDir   `json:"in" jsonschema:"入"`
		Out odDir   `json:"out"`
		U   odStats `json:"u"`
	}]()
	want := " | 返回: {in: odDir 入; out: odDir; u: {avg: number 均值}} | 其中 odDir: {avg: number 均值; points: integer}"
	if got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}
