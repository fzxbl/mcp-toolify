package confirmclient

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestAuthorizationExpiry(t *testing.T) {
	start := time.Date(2028, 1, 30, 16, 1, 0, 0, time.UTC)
	end := monthLater(start)
	if !end.Equal(time.Date(2028, 2, 28, 16, 1, 0, 0, time.UTC)) {
		t.Fatal(end)
	}
	g := authorization{Tools: []string{"scale"}, Issued: start, Until: end}
	if !g.allows(start, "scale") || !g.allows(end.Add(-1), "scale") || g.allows(end, "scale") || g.allows(start.Add(-1), "scale") {
		t.Fatal("wrong interval")
	}
	g.Until = end.Add(time.Second)
	if g.allows(start, "scale") {
		t.Fatal("overlong grant")
	}
}

func TestAuthorizationIsolation(t *testing.T) {
	ctx := t.Context()
	db := map[string][]byte{}
	replica := func(service string) *Authorizations {
		return &Authorizations{Service: service,
			Load: func(_ context.Context, k string) ([]byte, error) { return db[k], nil },
			Save: func(_ context.Context, k string, v []byte, _ time.Duration) error { db[k] = v; return nil },
		}
	}
	a, b, c := replica("aliyun"), replica("aliyun"), replica("volcengine")
	now := time.Now()
	key := a.key("token", "alice")
	grant := authorization{Issued: now, Until: now.Add(time.Hour), Tools: []string{"call_api"}}
	if err := a.replace(ctx, key, grant); err != nil {
		t.Fatal(err)
	}
	if !b.Allows(ctx, "token", "alice", "call_api") || c.Allows(ctx, "token", "alice", "call_api") ||
		b.Allows(ctx, "other", "alice", "call_api") || b.Allows(ctx, "token", "bob", "call_api") {
		t.Fatal("wrong grant scope")
	}
	if err := b.replace(ctx, key, authorization{}); err != nil || a.Allows(ctx, "token", "alice", "call_api") {
		t.Fatal("revocation", err)
	}
	db[key] = []byte("bad")
	if a.Allows(ctx, "token", "alice", "call_api") {
		t.Fatal("corrupt grant")
	}
}

func TestAuthorizationScopeHints(t *testing.T) {
	known := func(name string) bool { return name == "scale" }
	for _, tt := range []struct {
		input               string
		lookup              func(string) bool
		wantHint, wantError bool
	}{
		{`{"scope":"tools","tools":[{"name":"scale","purpose":"scale deployment"}]}`, known, false, false},
		{`{"scope":"global"}`, known, true, false},
		{`{"scope":"revoke"}`, known, false, false},
		{`{"scope":"global"}`, nil, false, false},
		{`{"scope":"revoke"}`, nil, false, false},
		{`{"scope":"tools","tools":[{"name":"call_api","purpose":"one operation"}]}`, nil, false, true},
	} {
		var in AuthorizationInput
		if err := json.Unmarshal([]byte(tt.input), &in); err != nil {
			t.Fatal(err)
		}
		message, _, err := in.prompt(tt.lookup)
		if (err != nil) != tt.wantError || strings.Contains(message, "可以只授权部分工具") != tt.wantHint {
			t.Fatalf("%s: %s (%v)", tt.input, message, err)
		}
	}
}
