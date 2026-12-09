package confirm

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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

// event2 产出 schema 2.0 的 card.action.trigger 明文事件（真实飞书形状，operator/action 在 event 下）。
func event2(action, cardToken, openID string) string {
	return `{"schema":"2.0","header":{"event_type":"card.action.trigger","token":"vt"},` +
		`"event":{"operator":{"open_id":"` + openID + `"},` +
		`"action":{"tag":"button","value":{"action":"` + action + `","token":"` + cardToken + `",` +
		`"tool":"siflow.pod_open","rule":"capability=write","requester":"` + openID + `","params":"{}"}}}}`
}

func TestCallback_KeepsTitleAndReason(t *testing.T) {
	// 按钮 value 回传的规则标题与理由必须原样出现在结果卡上，点击后不丢上下文。
	w := newWaiters()
	ch, _ := w.register("tok", "ou_req")
	h := newCallbackHandler(w, testKey, "open_id", "", nil)
	body := `{"operator":{"open_id":"ou_req"},"action":{"value":{"action":"approve","token":"tok",` +
		`"tool":"t","requester":"ou_req","params":"{}","reason":"写操作","title":"[PROD] 删除 pods/foo"}}}`
	rec := run(h, signedReq(body, testKey))
	out := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(out, "[PROD] 删除 pods/foo") || !strings.Contains(out, "写操作") {
		t.Fatalf("%d %s", rec.Code, out)
	}
	if d, ok := <-ch; !ok || !d.Approved {
		t.Fatalf("%+v %v", d, ok)
	}
}

// encReq 把明文事件按飞书加密信封 {"encrypt":...} 包好，并对该密文 body 签名（签名覆盖原始 body）。
func encReq(t *testing.T, plaintext, key string) *http.Request {
	body := `{"encrypt":"` + testEncrypt(t, plaintext, key) + `"}`
	return signedReq(body, key)
}

// unsignedReq 产出无签名、明文 body 的请求（用于防伪造用例）。
func unsignedReq(body string) *http.Request {
	return httptest.NewRequest(http.MethodPost, routePattern, strings.NewReader(body))
}

func TestTokenExtractor(t *testing.T) {
	ex := tokenExtractor(testKey)
	// 明文 schema 2.0 事件：解出 event.action.value.token，且 body 读后可再读（复位）。
	body := event2("approve", "tok1", "ou_1")
	r := httptest.NewRequest(http.MethodPost, routePattern, strings.NewReader(body))
	if got := ex(r); got != "tok1" {
		t.Fatalf("plaintext token=%q", got)
	}
	if b, _ := io.ReadAll(r.Body); string(b) != body {
		t.Fatalf("body not reset: %q", b)
	}
	// 加密信封：解密后解出 token。
	encBody := `{"encrypt":"` + testEncrypt(t, event2("approve", "tok2", "ou_1"), testKey) + `"}`
	re := httptest.NewRequest(http.MethodPost, routePattern, strings.NewReader(encBody))
	if got := ex(re); got != "tok2" {
		t.Fatalf("encrypted token=%q", got)
	}
	if b, _ := io.ReadAll(re.Body); string(b) != encBody {
		t.Fatalf("encrypted body not reset")
	}
	// 无 token 的 body → 空。
	r2 := httptest.NewRequest(http.MethodPost, routePattern, strings.NewReader(`{"a":1}`))
	if got := ex(r2); got != "" {
		t.Fatalf("want empty, got %q", got)
	}
}

func TestCallbackEncrypted(t *testing.T) {
	setup := func() (*waiters, http.Handler, <-chan Decision) {
		w := newWaiters()
		ch, _ := w.register("tok", "ou_req")
		return w, newCallbackHandler(w, testKey, "open_id", "", nil), ch
	}
	recv := func(ch <-chan Decision) (Decision, bool) {
		select {
		case d := <-ch:
			return d, true
		default:
			return Decision{}, false
		}
	}

	t.Run("encrypted approve by requester", func(t *testing.T) {
		_, h, ch := setup()
		rec := run(h, encReq(t, event2("approve", "tok", "ou_req"), testKey))
		d, ok := recv(ch)
		body := rec.Body.String()
		if rec.Code != 200 || !ok || !d.Approved || d.Kind != "approved" || d.Operator != "ou_req" ||
			!strings.Contains(body, "已同意") || strings.Contains(body, `"action":"approve"`) ||
			!strings.Contains(body, "siflow.pod_open") {
			t.Fatalf("%d %s %+v %v", rec.Code, rec.Body, d, ok)
		}
	})
	t.Run("encrypted bad signature", func(t *testing.T) {
		_, h, ch := setup()
		body := `{"encrypt":"` + testEncrypt(t, event2("approve", "tok", "ou_req"), testKey) + `"}`
		rec := run(h, signedReq(body, "wrong-key")) // 用错 key 签名
		if rec.Code != 401 || strings.Contains(rec.Body.String(), "card") {
			t.Fatalf("want 401 no card: %d %s", rec.Code, rec.Body)
		}
		if _, ok := recv(ch); ok {
			t.Fatal("delivered")
		}
	})
	t.Run("encrypted url_verification", func(t *testing.T) {
		_, h, ch := setup()
		rec := run(h, encReq(t, `{"type":"url_verification","challenge":"c2"}`, testKey))
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"challenge":"c2"`) {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		if _, ok := recv(ch); ok {
			t.Fatal("delivered")
		}
	})
	t.Run("forgery guard: unsigned plaintext card action rejected", func(t *testing.T) {
		_, h, ch := setup()
		rec := run(h, unsignedReq(event2("approve", "tok", "ou_req")))
		if rec.Code == 200 && strings.Contains(rec.Body.String(), "已同意") {
			t.Fatalf("unsigned plaintext card action must not be approved: %d %s", rec.Code, rec.Body)
		}
		if _, ok := recv(ch); ok {
			t.Fatal("delivered a forged unsigned card action")
		}
	})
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
		return w, newCallbackHandler(w, testKey, idType, "", nil), ch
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
		if rec.Code != 200 || !strings.Contains(body, "已同意") || strings.Contains(body, `"action":"approve"`) || !ok || !d.Approved || d.Kind != "approved" || d.Operator != "ou_req" || d.Token != "tok" || d.DecidedAt.IsZero() {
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
		h := newCallbackHandler(w, testKey, "user_id", "", nil)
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

// nsEvent 产出带 ns 的 schema 2.0 明文事件。
func nsEvent(ns string) string {
	return `{"schema":"2.0","header":{"event_type":"card.action.trigger"},"event":{"operator":{"open_id":"u1"},` +
		`"action":{"value":{"action":"approve","token":"tk-unregistered","ns":"` + ns + `"}}}}`
}

type upstreamProbe struct {
	srv  *httptest.Server
	hits int32
	body string
	hdr  http.Header
	path string
}

func newUpstream(t *testing.T, resp string) *upstreamProbe {
	t.Helper()
	u := &upstreamProbe{}
	u.srv = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&u.hits, 1)
		b, _ := io.ReadAll(r.Body)
		u.body, u.hdr, u.path = string(b), r.Header.Clone(), r.URL.Path
		_, _ = rw.Write([]byte(resp))
	}))
	t.Cleanup(u.srv.Close)
	return u
}

func fwdHandler(selfNs string, fw map[string]forwardTarget) http.Handler {
	return newCallbackHandler(newWaiters(), testKey, "open_id", selfNs, fw)
}

func TestCallback_ForwardsMatchingNs(t *testing.T) {
	up := newUpstream(t, `{"from":"upstream"}`)
	r := encReq(t, nsEvent("vecli"), testKey)
	raw, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(strings.NewReader(string(raw)))
	h := fwdHandler("self", map[string]forwardTarget{"vecli": {upstream: up.srv.URL + "/vecli/cb", mode: forwardModeRaw}})
	rec := run(h, r)
	if rec.Body.String() != `{"from":"upstream"}` {
		t.Fatalf("resp=%q", rec.Body.String())
	}
	if up.body != string(raw) {
		t.Fatalf("body mismatch: %q vs %q", up.body, raw)
	}
	for _, k := range []string{"X-Lark-Signature", "X-Lark-Request-Timestamp", "X-Lark-Request-Nonce"} {
		if up.hdr.Get(k) != r.Header.Get(k) || up.hdr.Get(k) == "" {
			t.Fatalf("header %s: %q vs %q", k, up.hdr.Get(k), r.Header.Get(k))
		}
	}
	if up.hdr.Get("X-Confirm-Forwarded") != "1" {
		t.Fatal("missing X-Confirm-Forwarded")
	}
	if up.path != "/vecli/cb" {
		t.Fatalf("path=%q", up.path)
	}
}

func TestCallback_UpstreamDown_5xx(t *testing.T) {
	dead := httptest.NewServer(http.NotFoundHandler())
	addr := dead.URL
	dead.Close()
	rec := run(fwdHandler("self", map[string]forwardTarget{"vecli": {upstream: addr, mode: forwardModeRaw}}), encReq(t, nsEvent("vecli"), testKey))
	if rec.Code < 500 {
		t.Fatalf("code=%d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), addr) {
		t.Fatalf("leaks upstream: %q", rec.Body.String())
	}
}

func TestCallback_LoopGuard_Local(t *testing.T) {
	up := newUpstream(t, "x")
	r := encReq(t, nsEvent("vecli"), testKey)
	r.Header.Set("X-Confirm-Forwarded", "1")
	rec := run(fwdHandler("self", map[string]forwardTarget{"vecli": {upstream: up.srv.URL, mode: forwardModeRaw}}), r)
	if up.hits != 0 {
		t.Fatal("forwarded despite loop guard")
	}
	if !strings.Contains(rec.Body.String(), "expired") && !strings.Contains(rec.Body.String(), "超时") {
		t.Fatalf("not local expired: %s", rec.Body.String())
	}
}

func TestCallback_UrlVerification_NotForwarded(t *testing.T) {
	up := newUpstream(t, "x")
	body := `{"type":"url_verification","challenge":"abc"}`
	rec := run(fwdHandler("self", map[string]forwardTarget{"vecli": {upstream: up.srv.URL, mode: forwardModeRaw}}), signedReq(body, testKey))
	if up.hits != 0 || !strings.Contains(rec.Body.String(), `"challenge":"abc"`) {
		t.Fatalf("hits=%d body=%s", up.hits, rec.Body.String())
	}
}

func TestCallback_UnknownNs_Local(t *testing.T) {
	up := newUpstream(t, "x")
	rec := run(fwdHandler("self", map[string]forwardTarget{"vecli": {upstream: up.srv.URL, mode: forwardModeRaw}}), encReq(t, nsEvent("other"), testKey))
	if up.hits != 0 || rec.Code != 200 {
		t.Fatalf("hits=%d code=%d", up.hits, rec.Code)
	}
}

func TestCallback_SelfNs_Local(t *testing.T) {
	up := newUpstream(t, "x")
	rec := run(fwdHandler("vecli", map[string]forwardTarget{"vecli": {upstream: up.srv.URL, mode: forwardModeRaw}}), encReq(t, nsEvent("vecli"), testKey))
	if up.hits != 0 || rec.Code != 200 {
		t.Fatalf("hits=%d code=%d", up.hits, rec.Code)
	}
}
