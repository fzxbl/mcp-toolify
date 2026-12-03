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
