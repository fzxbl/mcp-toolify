package confirm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

type fakeFeishu struct {
	srv        *httptest.Server
	tokenCalls int32
	msgQuery   string
	msgBody    map[string]string
	msgAuth    string
	msgCode    int
}

func newFakeFeishu(t *testing.T) *fakeFeishu {
	f := &fakeFeishu{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/tenant_access_token/internal"):
			atomic.AddInt32(&f.tokenCalls, 1)
			io.WriteString(w, `{"code":0,"tenant_access_token":"tat-1","expire":7200}`)
		case strings.HasSuffix(r.URL.Path, "/im/v1/messages"):
			f.msgQuery = r.URL.Query().Get("receive_id_type")
			f.msgAuth = r.Header.Get("Authorization")
			b, _ := io.ReadAll(r.Body)
			json.Unmarshal(b, &f.msgBody)
			io.WriteString(w, `{"code":`+itoa(f.msgCode)+`,"msg":"boom"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }

func testOp() Operation {
	return Operation{Tool: "ecs_delete", MatchedSelector: "ecs_*", Requester: "alice", Replica: "r1",
		Params: json.RawMessage(`{"id":"i-1"}`)}
}

func TestFeishuSendConfirmCard(t *testing.T) {
	f := newFakeFeishu(t)
	c := newFeishuClient("app", "sec")
	c.baseURL = f.srv.URL
	if err := c.SendConfirmCard(context.Background(), "user_id", "u-9", "tok-123", testOp(), ""); err != nil {
		t.Fatal(err)
	}
	if f.msgQuery != "user_id" || f.msgBody["receive_id"] != "u-9" || f.msgBody["msg_type"] != "interactive" {
		t.Fatalf("bad request: %q %v", f.msgQuery, f.msgBody)
	}
	if f.msgAuth != "Bearer tat-1" {
		t.Fatalf("auth = %q", f.msgAuth)
	}
	var card struct {
		Elements []struct {
			Tag  string `json:"tag"`
			Text struct {
				Tag     string `json:"tag"`
				Content string `json:"content"`
			} `json:"text"`
			Actions []struct {
				Value map[string]string `json:"value"`
			} `json:"actions"`
		} `json:"elements"`
	}
	if err := json.Unmarshal([]byte(f.msgBody["content"]), &card); err != nil {
		t.Fatal(err)
	}
	var sawParams, sawBtn bool
	for _, e := range card.Elements {
		if strings.HasPrefix(e.Text.Content, "参数") {
			sawParams = true
			if e.Text.Tag != "plain_text" {
				t.Fatalf("params node tag = %q", e.Text.Tag)
			}
		}
		for _, a := range e.Actions {
			sawBtn = true
			if a.Value["token"] != "tok-123" || a.Value["action"] == "" {
				t.Fatalf("bad button value %v", a.Value)
			}
		}
	}
	if !sawParams || !sawBtn {
		t.Fatalf("params=%v btn=%v", sawParams, sawBtn)
	}
}

func TestFeishuCodeNonZero(t *testing.T) {
	f := newFakeFeishu(t)
	f.msgCode = 99
	c := newFeishuClient("app", "sec")
	c.baseURL = f.srv.URL
	if err := c.SendConfirmCard(context.Background(), "open_id", "x", "t", testOp(), ""); err == nil {
		t.Fatal("expected error")
	}
}

func TestFeishuTenantTokenCached(t *testing.T) {
	f := newFakeFeishu(t)
	c := newFeishuClient("app", "sec")
	c.baseURL = f.srv.URL
	for i := 0; i < 2; i++ {
		if err := c.SendConfirmCard(context.Background(), "open_id", "x", "t", testOp(), ""); err != nil {
			t.Fatal(err)
		}
	}
	if n := atomic.LoadInt32(&f.tokenCalls); n != 1 {
		t.Fatalf("token calls = %d", n)
	}
}

func TestVerifyCardSignature(t *testing.T) {
	sum := sha256.Sum256([]byte("1700" + "nn" + "key" + `{"a":1}`))
	sig := hex.EncodeToString(sum[:])
	if !verifyCardSignature("1700", "nn", "key", `{"a":1}`, sig) {
		t.Fatal("valid rejected")
	}
	for _, c := range [][5]string{
		{"1701", "nn", "key", `{"a":1}`, sig},
		{"1700", "nx", "key", `{"a":1}`, sig},
		{"1700", "nn", "kex", `{"a":1}`, sig},
		{"1700", "nn", "key", `{"a":2}`, sig},
		{"1700", "nn", "key", `{"a":1}`, flipLast(sig)},
		{"1700", "nn", "key", `{"a":1}`, ""},
	} {
		if verifyCardSignature(c[0], c[1], c[2], c[3], c[4]) {
			t.Fatalf("tampered accepted: %v", c)
		}
	}
}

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

func flipLast(s string) string {
	last := byte('0')
	if s[len(s)-1] == '0' {
		last = '1'
	}
	return s[:len(s)-1] + string(last)
}

func cardButtonValues(t *testing.T, card map[string]interface{}) []map[string]interface{} {
	t.Helper()
	var out []map[string]interface{}
	for _, el := range card["elements"].([]interface{}) {
		m, ok := el.(map[string]interface{})
		if !ok || m["tag"] != "action" {
			continue
		}
		for _, a := range m["actions"].([]interface{}) {
			out = append(out, a.(map[string]interface{})["value"].(map[string]interface{}))
		}
	}
	if len(out) != 2 {
		t.Fatalf("want 2 buttons, got %d", len(out))
	}
	return out
}

func TestBuildConfirmCard_NsPresent(t *testing.T) {
	for _, v := range cardButtonValues(t, buildConfirmCard("tok", testOp(), "sre-mcp")) {
		if v["ns"] != "sre-mcp" || v["token"] != "tok" || v["action"] == nil {
			t.Fatalf("bad value: %v", v)
		}
	}
}

func TestBuildConfirmCard_NsEmpty(t *testing.T) {
	for _, v := range cardButtonValues(t, buildConfirmCard("tok", testOp(), "")) {
		if _, ok := v["ns"]; ok {
			t.Fatalf("ns key must be absent: %v", v)
		}
	}
}
