package main

import (
	"strings"
	"testing"
)

func TestCheckUnique(t *testing.T) {
	load := func(paths ...string) [][]Candidate {
		var out [][]Candidate
		for _, p := range paths {
			c, err := parseCandidates(p)
			if err != nil {
				t.Fatalf("parse %s: %v", p, err)
			}
			out = append(out, c)
		}
		return out
	}
	t.Run("dup tool", func(t *testing.T) {
		err := checkUnique(load("./testdata/case_dup_tool"))
		if err == nil || !strings.Contains(err.Error(), "duplicate tool name") || !strings.Contains(err.Error(), "dup__same") {
			t.Fatalf("err = %v", err)
		}
		if strings.Count(err.Error(), "foo.go:") != 2 {
			t.Errorf("应含两处位置: %v", err)
		}
	})
	t.Run("dup pkg", func(t *testing.T) {
		err := checkUnique(load("./testdata/case_dup_pkg_a/x", "./testdata/case_dup_pkg_b/x"))
		if err == nil || !strings.Contains(err.Error(), "duplicate package name") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("invalid tool name", func(t *testing.T) {
		long := strings.Repeat("a", 65)
		for _, name := range []string{"pkg.tool", "has space", "中文", long} {
			cands := [][]Candidate{{{PkgName: "pkg", Name: "Tool", ToolName: name, Pos: "foo.go:1"}}}
			err := checkUnique(cands)
			if err == nil || !strings.Contains(err.Error(), "invalid tool name") {
				t.Errorf("name %q: err = %v", name, err)
			}
		}
		ok := [][]Candidate{{
			{PkgName: "pkg", Name: "GetThing", Pos: "foo.go:1"},
			{PkgName: "pkg", Name: "X", ToolName: "a-b_C9", Pos: "foo.go:2"},
			{PkgName: "pkg", Name: "Y", ToolName: strings.Repeat("a", 64), Pos: "foo.go:3"},
		}}
		if err := checkUnique(ok); err != nil {
			t.Fatal(err)
		}
		if got := toolNameOf(ok[0][0]); got != "pkg__get_thing" {
			t.Errorf("默认工具名 = %q, want pkg__get_thing", got)
		}
	})
	t.Run("ok", func(t *testing.T) {
		if err := checkUnique(load("./testdata/case_simple", "./testdata/case_write")); err != nil {
			t.Fatal(err)
		}
	})
}

func TestCheckIdentCollisions(t *testing.T) {
	load := func(paths ...string) [][]Candidate {
		var out [][]Candidate
		for _, p := range paths {
			c, err := parseCandidates(p)
			if err != nil {
				t.Fatalf("parse %s: %v", p, err)
			}
			out = append(out, c)
		}
		return out
	}
	bad := []struct {
		name  string
		paths []string
		ident string
	}{
		{"func vs method", []string{"./testdata/case_bad_ident_func_method"}, "handle_case_bad_ident_func_method_Orders_Get"},
		{"recv underscore", []string{"./testdata/case_bad_ident_recv"}, "handle_case_bad_ident_recv_A_B_C"},
		{"mixed-case pkg", []string{"./testdata/case_bad_ident_pkg_a/x", "./testdata/case_bad_ident_pkg_b/x"}, "ABCInput"},
		{"pkg case register", []string{"./testdata/case_bad_ident_pkg_c/x", "./testdata/case_bad_ident_pkg_d/x"}, "Register_Foo"},
	}
	for _, c := range bad {
		t.Run(c.name, func(t *testing.T) {
			pkgs := load(c.paths...)
			if err := checkUnique(pkgs); err != nil {
				t.Fatalf("checkUnique 不应先失败: %v", err)
			}
			err := checkIdentCollisions(pkgs)
			if err == nil || !strings.Contains(err.Error(), "generated identifier collision") || !strings.Contains(err.Error(), c.ident) {
				t.Fatalf("err = %v", err)
			}
			if strings.Count(err.Error(), "foo.go:") != 2 {
				t.Errorf("应含两处位置: %v", err)
			}
		})
	}
	t.Run("invalid tool name", func(t *testing.T) {
		long := strings.Repeat("a", 65)
		for _, name := range []string{"pkg.tool", "has space", "中文", long} {
			cands := [][]Candidate{{{PkgName: "pkg", Name: "Tool", ToolName: name, Pos: "foo.go:1"}}}
			err := checkUnique(cands)
			if err == nil || !strings.Contains(err.Error(), "invalid tool name") {
				t.Errorf("name %q: err = %v", name, err)
			}
		}
		ok := [][]Candidate{{
			{PkgName: "pkg", Name: "GetThing", Pos: "foo.go:1"},
			{PkgName: "pkg", Name: "X", ToolName: "a-b_C9", Pos: "foo.go:2"},
			{PkgName: "pkg", Name: "Y", ToolName: strings.Repeat("a", 64), Pos: "foo.go:3"},
		}}
		if err := checkUnique(ok); err != nil {
			t.Fatal(err)
		}
		if got := toolNameOf(ok[0][0]); got != "pkg__get_thing" {
			t.Errorf("默认工具名 = %q, want pkg__get_thing", got)
		}
	})
	t.Run("ok", func(t *testing.T) {
		pkgs := load("./testdata/case_simple", "./testdata/case_method", "./testdata/case_ctx")
		if err := checkIdentCollisions(pkgs); err != nil {
			t.Fatal(err)
		}
	})
}
