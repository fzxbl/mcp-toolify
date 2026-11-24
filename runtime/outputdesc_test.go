package runtime

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"
)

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
	got := OutputDesc[odThing]()
	want := " | 返回: {name: string 资源名; n: integer; opt?: string}"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestOutputDesc_NoDescEmpty(t *testing.T) {
	if got := OutputDesc[struct {
		A int `json:"a"`
	}](); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}

func TestOutputDesc_EmbedAndTime(t *testing.T) {
	want := " | 返回: {id: string 主键; at: string}"
	if got := OutputDesc[odEmbed](); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestOutputDesc_WrapSliceAndMap(t *testing.T) {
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
	want := " | 返回: {v: any 任意}"
	if got := OutputDesc[struct {
		V any `json:"v" jsonschema:"任意"`
	}](); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestOutputDesc_Depth(t *testing.T) {
	want := " | 返回: {l2: {l3: {l4: object}} 二层}"
	if got := OutputDesc[odDeep](); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestOutputDesc_CycleEmpty(t *testing.T) {
	if got := OutputDesc[odNode](); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}

func TestOutputDesc_TruncateUTF8(t *testing.T) {
	s := &jsonschema.Schema{Type: "object", Properties: map[string]*jsonschema.Schema{
		"a": {Type: "string", Description: strings.Repeat("长", 2000)},
	}}
	got := renderOutputDesc(s)
	if !utf8.ValidString(got) || utf8.RuneCountInString(got) != 1024 || !strings.HasSuffix(got, "…") {
		t.Fatalf("bad truncation: valid=%v runes=%d", utf8.ValidString(got), utf8.RuneCountInString(got))
	}
}

// TestTruncateRunes_NonPositive max <= 0 时返回 ""，不得 panic（runes[:max-1] 越界）。
func TestTruncateRunes_NonPositive(t *testing.T) {
	for _, max := range []int{0, -1} {
		if got := truncateRunes("长长长", max); got != "" {
			t.Errorf("truncateRunes(_, %d) = %q, want empty", max, got)
		}
	}
}
