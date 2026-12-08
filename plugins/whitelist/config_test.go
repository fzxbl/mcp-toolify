package whitelist

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

func TestNormalizeOK(t *testing.T) {
	t.Setenv("WL_USERS", " ou_a, ou_b ,ou_a,, svc-robot ")
	got, err := Section{Tools: []string{"risk=high", " pkg=billing "}, UsersEnv: "WL_USERS"}.normalize()
	if err != nil {
		t.Fatal(err)
	}
	if len(got.users) != 3 {
		t.Fatalf("users=%d, want 3", len(got.users))
	}
	for _, id := range []string{"ou_a", "ou_b", "svc-robot"} {
		if !got.allowed(id) {
			t.Errorf("allowed(%q) = false", id)
		}
	}
	for _, id := range []string{"OU_A", "", " ou_a"} {
		if got.allowed(id) {
			t.Errorf("allowed(%q) = true", id)
		}
	}
	if want := []string{"risk=high", "pkg=billing"}; !reflect.DeepEqual(got.exprs, want) {
		t.Fatalf("exprs=%q, want %q", got.exprs, want)
	}
}

func TestNormalizeEmptyValueMeansEmptyList(t *testing.T) {
	t.Setenv("WL_USERS", "")
	got, err := Section{Tools: []string{"risk=high"}, UsersEnv: "WL_USERS"}.normalize()
	if err != nil {
		t.Fatal(err)
	}
	if got.users == nil || len(got.users) != 0 {
		t.Fatalf("users=%v, want non-nil empty", got.users)
	}
	if got.allowed("ou_a") {
		t.Fatal("empty list must deny everyone")
	}
}

func TestNormalizeOnlySeparators(t *testing.T) {
	t.Setenv("WL_USERS", " , ,")
	got, err := Section{Tools: []string{"risk=high"}, UsersEnv: "WL_USERS"}.normalize()
	if err != nil {
		t.Fatal(err)
	}
	if got.users == nil || len(got.users) != 0 {
		t.Fatalf("users=%v, want non-nil empty", got.users)
	}
}

func TestNormalizeErrors(t *testing.T) {
	t.Setenv("WL_USERS", "ou_a")
	unset := "WL_TEST_UNSET_VAR"
	if v, ok := os.LookupEnv(unset); ok {
		t.Cleanup(func() { os.Setenv(unset, v) })
	}
	os.Unsetenv(unset)

	cases := []struct {
		name string
		sec  Section
		want string
	}{
		{"tools empty", Section{UsersEnv: "WL_USERS"}, "tools"},
		{"tools blank entry", Section{Tools: []string{"risk=high", "  "}, UsersEnv: "WL_USERS"}, "tools"},
		{"tools syntax", Section{Tools: []string{"risk in (a"}, UsersEnv: "WL_USERS"}, "语法"},
		{"users_env empty", Section{Tools: []string{"risk=high"}}, "users_env"},
		{"users_env blank", Section{Tools: []string{"risk=high"}, UsersEnv: "  "}, "users_env"},
		{"users_env unset", Section{Tools: []string{"risk=high"}, UsersEnv: unset}, "未设置"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.sec.normalize()
			if err == nil {
				t.Fatal("want error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err=%q, want contains %q", err, tc.want)
			}
		})
	}
}

func TestFirstMatchOrder(t *testing.T) {
	t.Setenv("WL_USERS", "ou_a")
	sec, err := Section{Tools: []string{"pkg=billing", "risk=high"}, UsersEnv: "WL_USERS"}.normalize()
	if err != nil {
		t.Fatal(err)
	}
	if expr, ok := sec.firstMatch(map[string]string{"pkg": "billing", "risk": "high"}); !ok || expr != "pkg=billing" {
		t.Fatalf("firstMatch = (%q, %v), want (pkg=billing, true)", expr, ok)
	}
	if expr, ok := sec.firstMatch(map[string]string{"risk": "low"}); ok || expr != "" {
		t.Fatalf("firstMatch = (%q, %v), want (\"\", false)", expr, ok)
	}
}

func TestConfigDecodesTOML(t *testing.T) {
	var cfg Config
	if _, err := toml.Decode("[whitelist]\ntools = [\"risk=high\"]\nusers_env = \"X\"\n", &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Whitelist.Tools) != 1 || cfg.Whitelist.Tools[0] != "risk=high" || cfg.Whitelist.UsersEnv != "X" {
		t.Fatalf("decoded %+v", cfg.Whitelist)
	}
}
