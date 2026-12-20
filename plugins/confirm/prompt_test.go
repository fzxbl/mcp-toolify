package confirm

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParamsSummaryRedacts(t *testing.T) {
	out := paramsSummary(json.RawMessage(`{"password":"hunter2","secret_key":"abc","nested":{"token":"tk-xyz"},"name":"ok","ak":"AKLTabcdefghijklmnop"}`))
	for _, bad := range []string{"hunter2", "abc\"", "tk-xyz", "AKLTabcdefghijklmnop"} {
		if strings.Contains(out, bad) {
			t.Fatalf("leaked %q in %s", bad, out)
		}
	}
	if !strings.Contains(out, "ok") {
		t.Fatalf("lost benign field: %s", out)
	}
}

func TestParamsSummaryTruncateAndEmpty(t *testing.T) {
	long := json.RawMessage(`{"x":"` + strings.Repeat("a", 2000) + `"}`)
	if got := paramsSummary(long); len(got) > 500+len("…") {
		t.Fatalf("len = %d", len(got))
	}
	for _, e := range []json.RawMessage{nil, json.RawMessage(``), json.RawMessage(`null`), json.RawMessage(`{}`)} {
		if got := paramsSummary(e); got != "(无)" {
			t.Fatalf("%q -> %q", e, got)
		}
	}
}
