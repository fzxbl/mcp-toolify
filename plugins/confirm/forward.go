package confirm

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"
)

// forwardedHeader 标记该回调已被转发过一次，接收方据此不再转发，防止环路。
const forwardedHeader = "X-Confirm-Forwarded"

// forwardResponseHeaderTimeout 限制等待上游响应头的时间，避免已连接但挂起的上游长期占住 handler。
const forwardResponseHeaderTimeout = 10 * time.Second

// forwardToUpstream 把回调的原始 body 与飞书头原样反代到 upstream（含路径）。
// 不剥离 X-Lark-* 头：上游需要用它们重新验签、解密。
func forwardToUpstream(rw http.ResponseWriter, r *http.Request, upstream string, raw []byte) {
	u, err := url.Parse(upstream)
	if err != nil || u.Host == "" {
		slog.Error("[mcp] confirm: 转发 upstream 无效", "upstream", upstream)
		http.Error(rw, "bad gateway", http.StatusBadGateway)
		return
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = forwardResponseHeaderTimeout
	rp := &httputil.ReverseProxy{
		Transport:     tr,
		FlushInterval: -1,
		Director: func(req *http.Request) {
			req.URL.Scheme = u.Scheme
			req.URL.Host = u.Host
			req.URL.Path = u.Path
			req.URL.RawPath = u.RawPath
			req.Host = u.Host
			req.Header.Set(forwardedHeader, "1")
			req.Body = io.NopCloser(bytes.NewReader(raw))
			req.ContentLength = int64(len(raw))
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			slog.Error("[mcp] confirm: 回调转发失败", "upstream", upstream, "err", err.Error())
			http.Error(w, "bad gateway", http.StatusBadGateway)
		},
	}
	rp.ServeHTTP(rw, r)
}

// plaintextForwardTimeout 是明文转发的整体超时：飞书要求回调 3 秒内响应，留出余量。
const plaintextForwardTimeout = 2500 * time.Millisecond

// forwardFailedToast 是明文转发失败时回给飞书的 toast（HTTP 200，卡片不变）。
const forwardFailedToast = `{"toast":{"type":"error","content":"操作未送达，请稍后重试"}}`

// forwardPlaintext 把已验签/解密的回调明文以未签名 JSON POST 给 upstream，并回写其响应。
// 不带 X-Lark-* 头；仅带 forwardedHeader 防环路。upstream 非 2xx、超时或不可达时回 200 + 错误 toast，
// 不暴露 upstream 地址。调用方须保证 plain 来自已鉴权的回调。
func forwardPlaintext(rw http.ResponseWriter, ns, upstream string, plain []byte) {
	start := time.Now()
	fail := func(status int, err error) {
		args := []any{"ns", ns, "upstream", upstream, "status", status, "elapsed", time.Since(start)}
		if err != nil {
			args = append(args, "err", err.Error())
		}
		slog.Error("[mcp] confirm: 明文转发失败", args...)
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(http.StatusOK)
		_, _ = rw.Write([]byte(forwardFailedToast))
	}
	req, err := http.NewRequest(http.MethodPost, upstream, bytes.NewReader(plain))
	if err != nil {
		fail(0, err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(forwardedHeader, "1")
	resp, err := (&http.Client{
		Timeout: plaintextForwardTimeout,
		// 不跟随重定向：避免明文被带到未配置的地址；3xx 按失败处理。
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}).Do(req)
	if err != nil {
		fail(0, err)
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCallbackBody))
	if err != nil {
		fail(resp.StatusCode, err)
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		fail(resp.StatusCode, nil)
		return
	}
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "application/json"
	}
	rw.Header().Set("Content-Type", ct)
	rw.WriteHeader(http.StatusOK)
	_, _ = rw.Write(body)
	slog.Info("[mcp] confirm: 明文转发", "ns", ns, "upstream", upstream, "status", resp.StatusCode, "elapsed", time.Since(start))
}
