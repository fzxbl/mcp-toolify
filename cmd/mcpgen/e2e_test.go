package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// e2eOutputObjectTest 写进生成目录，经 SDK 真实调用生成的 handler，检查 structuredContent 与文本输出。
const e2eOutputObjectTest = `package tools

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/fzxbl/mcp-toolify/runtime"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestOutputShapes(t *testing.T) {
	ctx := context.Background()
	s := mcp.NewServer(&mcp.Implementation{Name: "e2e", Version: "0"}, nil)
	Register_Case_output_object(s, runtime.RegisterOptions{})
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
		tool, args, structured, text string
	}{
		{"case_output_object__obj", ` + "`" + `{"name":"a"}` + "`" + `, ` + "`" + `{"name":"a","n":1}` + "`" + `, ""},
		{"case_output_object__obj_no_err", ` + "`" + `{"name":"a"}` + "`" + `, ` + "`" + `{"name":"a","n":0}` + "`" + `, ""},
		{"case_output_object__ptr", ` + "`" + `{"name":"a"}` + "`" + `, ` + "`" + `{"name":"a","n":2}` + "`" + `, ""},
		{"case_output_object__ptr", ` + "`" + `{"name":""}` + "`" + `, ` + "`" + `{"name":"","n":0}` + "`" + `, ""},
		{"case_output_object__map", ` + "`" + `{"name":"a"}` + "`" + `, ` + "`" + `{"a":3}` + "`" + `, ""},
		{"case_output_object__map", ` + "`" + `{"name":""}` + "`" + `, ` + "`" + `{}` + "`" + `, ""},
		{"case_output_object__list", ` + "`" + `{}` + "`" + `, ` + "`" + `{"result":[{"name":"a","n":0}]}` + "`" + `, ""},
		{"case_output_object__when", ` + "`" + `{}` + "`" + `, ` + "`" + `{"result":"1970-01-01T00:00:00Z"}` + "`" + `, ""},
		{"case_output_object__cust", ` + "`" + `{}` + "`" + `, ` + "`" + `{"result":"c"}` + "`" + `, ""},
		{"case_output_object__text", ` + "`" + `{"name":"a"}` + "`" + `, "", "{\n  \"name\": \"a\",\n  \"n\": 0\n}"},
	}
	for _, c := range cases {
		var args map[string]any
		_ = json.Unmarshal([]byte(c.args), &args)
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: c.tool, Arguments: args})
		if err != nil || res.IsError {
			b, _ := json.Marshal(res)
			t.Errorf("%s %s: err=%v res=%s", c.tool, c.args, err, b)
			continue
		}
		// SDK 会重新编码 structuredContent（key 排序），按 JSON 语义比较。
		gotB, _ := json.Marshal(res.StructuredContent)
		var got, want any
		_ = json.Unmarshal(gotB, &got)
		if c.structured != "" {
			_ = json.Unmarshal([]byte(c.structured), &want)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s %s: structuredContent = %s, want %s", c.tool, c.args, gotB, c.structured)
		}
		if c.text != "" {
			tc, _ := res.Content[0].(*mcp.TextContent)
			if tc == nil || tc.Text != c.text {
				t.Errorf("%s: text = %+v, want %q", c.tool, res.Content, c.text)
			}
		}
	}
}
`

func TestE2E_OutputObject(t *testing.T) {
	outDir := buildGenerated(t, "./testdata/case_output_object")
	if err := os.WriteFile(filepath.Join(outDir, "e2e_test.go"), []byte(e2eOutputObjectTest), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("go", "test", "-count=1", "./"+filepath.ToSlash(outDir)).CombinedOutput()
	if err != nil {
		t.Fatalf("generated e2e test failed: %v\n%s", err, out)
	}
}
