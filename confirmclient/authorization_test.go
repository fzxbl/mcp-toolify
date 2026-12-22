package confirmclient

import (
	"context"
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
