package confirm

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testKey = "enc-key"

func signedReq(body, key string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, routePattern, strings.NewReader(body))
	sum := sha256.Sum256([]byte("ts" + "nn" + key + body))
	r.Header.Set("X-Lark-Request-Timestamp", "ts")
	r.Header.Set("X-Lark-Request-Nonce", "nn")
	r.Header.Set("X-Lark-Signature", hex.EncodeToString(sum[:]))
	return r
}

func cbBody(action, token, idField, id string) string {
	return `{"operator":{"` + idField + `":"` + id + `"},"action":{"value":{"action":"` + action + `","token":"` + token + `"}}}`
}

func TestTokenFromCallbackBody(t *testing.T) {
	body := cbBody("approve", "tok1", "open_id", "ou_1")
	r := httptest.NewRequest(http.MethodPost, routePattern, strings.NewReader(body))
	if got := tokenFromCallbackBody(r); got != "tok1" {
		t.Fatalf("token=%q", got)
	}
	b, _ := io.ReadAll(r.Body)
	if string(b) != body {
		t.Fatalf("body not reset: %q", b)
	}
	r2 := httptest.NewRequest(http.MethodPost, routePattern, strings.NewReader(`{"a":1}`))
	if got := tokenFromCallbackBody(r2); got != "" {
		t.Fatalf("want empty, got %q", got)
	}
}

func run(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func TestCallback(t *testing.T) {
	setup := func(idType string) (*waiters, http.Handler, <-chan Decision) {
		w := newWaiters()
		ch, _ := w.register("tok", "ou_req")
		return w, newCallbackHandler(w, testKey, idType), ch
	}
	recv := func(ch <-chan Decision) (Decision, bool) {
		select {
		case d := <-ch:
			return d, true
		default:
			return Decision{}, false
		}
	}

	t.Run("challenge", func(t *testing.T) {
		_, h, ch := setup("open_id")
		rec := run(h, httptest.NewRequest(http.MethodPost, routePattern, strings.NewReader(`{"type":"url_verification","challenge":"abc"}`)))
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"challenge":"abc"`) {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		if strings.Contains(rec.Body.String(), `"card"`) {
			t.Fatalf("challenge 不应回卡片: %s", rec.Body)
		}
		if _, ok := recv(ch); ok {
			t.Fatal("delivered")
		}
	})
	t.Run("bad signature", func(t *testing.T) {
		_, h, ch := setup("open_id")
		rec := run(h, signedReq(cbBody("approve", "tok", "open_id", "ou_req"), "wrong"))
		if rec.Code != 401 {
			t.Fatalf("code %d", rec.Code)
		}
		if strings.Contains(rec.Body.String(), "card") {
			t.Fatalf("验签失败不应回卡片: %s", rec.Body)
		}
		if _, ok := recv(ch); ok {
			t.Fatal("delivered")
		}
	})
	t.Run("approve by requester", func(t *testing.T) {
		_, h, ch := setup("open_id")
		rec := run(h, signedReq(cbBody("approve", "tok", "open_id", "ou_req"), testKey))
		d, ok := recv(ch)
		body := rec.Body.String()
		if rec.Code != 200 || !strings.Contains(body, "已同意") || strings.Contains(body, `"tag":"action"`) || !ok || !d.Approved || d.Kind != "approved" || d.Operator != "ou_req" || d.Token != "tok" || d.DecidedAt.IsZero() {
			t.Fatalf("%d %s %+v %v", rec.Code, rec.Body, d, ok)
		}
	})
	t.Run("approve by other", func(t *testing.T) {
		_, h, ch := setup("open_id")
		rec := run(h, signedReq(cbBody("approve", "tok", "open_id", "ou_other"), testKey))
		d, ok := recv(ch)
		if !ok || d.Approved || d.Kind != "rejected" || !strings.Contains(rec.Body.String(), "已拒绝") {
			t.Fatalf("%s %+v %v", rec.Body, d, ok)
		}
	})
	t.Run("empty operator", func(t *testing.T) {
		_, h, ch := setup("user_id")
		// body only carries open_id; user_id requested -> empty operator
		run(h, signedReq(cbBody("approve", "tok", "open_id", "ou_req"), testKey))
		d, ok := recv(ch)
		if !ok || d.Approved {
			t.Fatalf("%+v %v", d, ok)
		}
	})
	t.Run("user_id extraction", func(t *testing.T) {
		w := newWaiters()
		ch, _ := w.register("tok", "u123")
		h := newCallbackHandler(w, testKey, "user_id")
		run(h, signedReq(cbBody("approve", "tok", "user_id", "u123"), testKey))
		d, ok := recv(ch)
		if !ok || !d.Approved || d.Operator != "u123" {
			t.Fatalf("%+v %v", d, ok)
		}
	})
	t.Run("reject", func(t *testing.T) {
		_, h, ch := setup("open_id")
		rec := run(h, signedReq(cbBody("reject", "tok", "open_id", "ou_req"), testKey))
		d, ok := recv(ch)
		if !ok || d.Approved || d.Kind != "rejected" || !strings.Contains(rec.Body.String(), "已拒绝") {
			t.Fatalf("%s %+v %v", rec.Body, d, ok)
		}
	})
	t.Run("unknown token", func(t *testing.T) {
		_, h, _ := setup("open_id")
		rec := run(h, signedReq(cbBody("approve", "nope", "open_id", "ou_req"), testKey))
		b := rec.Body.String()
		if rec.Code != 200 || !strings.Contains(b, "已超时") || strings.Contains(b, "已处理") {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
	})
	t.Run("bad action", func(t *testing.T) {
		_, h, ch := setup("open_id")
		rec := run(h, signedReq(cbBody("maybe", "tok", "open_id", "ou_req"), testKey))
		if rec.Code != 400 {
			t.Fatalf("code %d", rec.Code)
		}
		if _, ok := recv(ch); ok {
			t.Fatal("delivered")
		}
	})
}
