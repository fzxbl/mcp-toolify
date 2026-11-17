package runtime

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// optionalProbeInput 模拟 mcpgen 为含可选参数的工具生成的输入 struct：
// 可选字段一律带 omitempty；值类型、指针、切片三种可选形态各一个。
type optionalProbeInput struct {
	Query string   `json:"query"`
	Limit int      `json:"limit,omitempty"`
	From  *string  `json:"from,omitempty"`
	Cats  []string `json:"cats,omitempty"`
	Raw   any      `json:"raw,omitempty"`
}

func TestInputSchema_OptionalFieldsNotRequired(t *testing.T) {
	s := InputSchema[optionalProbeInput]()
	if !slices.Equal(s.Required, []string{"query"}) {
		t.Errorf("Required = %v, want [query]", s.Required)
	}
}

// 可选的值类型字段也必须接受 null：模型常对 Optional 参数显式传 null。
func TestInputSchema_OptionalValueFieldAcceptsNull(t *testing.T) {
	s := InputSchema[optionalProbeInput]()
	limit := s.Properties["limit"]
	if limit == nil {
		t.Fatal("missing property limit")
	}
	if !slices.Contains(limit.Types, "null") || !slices.Contains(limit.Types, "integer") {
		t.Errorf("limit: Type=%q Types=%v, want types containing null and integer", limit.Type, limit.Types)
	}
}

// 指针、切片本来就被 jsonschema-go 标成可 null，不能重复追加 "null"。
func TestInputSchema_NoDuplicateNull(t *testing.T) {
	s := InputSchema[optionalProbeInput]()
	for _, name := range []string{"limit", "from", "cats"} {
		p := s.Properties[name]
		n := 0
		for _, ty := range p.Types {
			if ty == "null" {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%s.Types = %v, want exactly one null", name, p.Types)
		}
	}
}

// 必填字段不放宽 null。
func TestInputSchema_RequiredFieldUntouched(t *testing.T) {
	s := InputSchema[optionalProbeInput]()
	q := s.Properties["query"]
	if q.Type != "string" || len(q.Types) != 0 {
		t.Errorf("query: Type=%q Types=%v, want plain string", q.Type, q.Types)
	}
}

// 同时保留 AnyInputSchema 的 interface{} 放宽语义。
func TestInputSchema_RelaxesInterface(t *testing.T) {
	s := InputSchema[optionalProbeInput]()
	raw := s.Properties["raw"]
	if len(raw.Types) != len(anyTypes) {
		t.Errorf("raw.Types = %v, want %v", raw.Types, anyTypes)
	}
}

// 端到端：经过 SDK 的入参校验后，只传必填 / 可选传 null / 可选传值 都应成功，
// 且 null 与缺省对 handler 等价（值类型得零值，指针/切片得 nil）。
func TestInputSchema_SDKAcceptsMissingAndNull(t *testing.T) {
	ctx := context.Background()
	s := mcp.NewServer(&mcp.Implementation{Name: "probe", Version: "0"}, nil)
	var got optionalProbeInput
	AddTool(s, &mcp.Tool{Name: "probe", InputSchema: InputSchema[optionalProbeInput]()},
		func(_ context.Context, _ *mcp.CallToolRequest, in optionalProbeInput) (*mcp.CallToolResult, any, error) {
			got = in
			return nil, map[string]any{"ok": true}, nil
		}, "probe", nil)

	st, ct := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	cases := []struct {
		name string
		args string
		want optionalProbeInput
	}{
		{"only required", `{"query":"q"}`, optionalProbeInput{Query: "q"}},
		{"explicit nulls", `{"query":"q","limit":null,"from":null,"cats":null}`, optionalProbeInput{Query: "q"}},
		{"values", `{"query":"q","limit":3,"from":"2024-01-01","cats":["cs.LG"]}`, func() optionalProbeInput {
			f := "2024-01-01"
			return optionalProbeInput{Query: "q", Limit: 3, From: &f, Cats: []string{"cs.LG"}}
		}()},
	}
	for _, c := range cases {
		got = optionalProbeInput{}
		var args map[string]any
		if err := json.Unmarshal([]byte(c.args), &args); err != nil {
			t.Fatal(err)
		}
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "probe", Arguments: args})
		if err != nil {
			t.Errorf("%s: CallTool err = %v", c.name, err)
			continue
		}
		if res.IsError {
			b, _ := json.Marshal(res.Content)
			t.Errorf("%s: tool error: %s", c.name, b)
			continue
		}
		gb, _ := json.Marshal(got)
		wb, _ := json.Marshal(c.want)
		if string(gb) != string(wb) {
			t.Errorf("%s: handler got %s, want %s", c.name, gb, wb)
		}
	}
}
