package confirmclient

import (
	"crypto/rand"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
)

// SessionID is an SDK GetSessionID for cloud services behind a round-robin ingress.
func SessionID() string {
	if ip := net.ParseIP(os.Getenv("MCP_POD_IP")); ip != nil {
		return ip.String() + "_" + rand.Text()
	}
	return rand.Text()
}

// Never send bearer tokens or prompts to an environment proxy.
var peerTransport = &http.Transport{}

// RouteSessions sends subsequent MCP messages to the pod that accepted initialize.
// Only the configured service's DNS can authorize a peer, never the client header.
func RouteSessions(next http.Handler) http.Handler {
	dns, self := os.Getenv("MCP_PEER_DNS"), net.ParseIP(os.Getenv("MCP_POD_IP"))
	if dns == "" || self == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := strings.Cut(r.Header.Get("Mcp-Session-Id"), "_")
		ip := net.ParseIP(host)
		if ip == nil || self.Equal(ip) {
			next.ServeHTTP(w, r)
			return
		}
		local, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
		if !ok || r.Header.Get("X-Mcp-Owner-Forwarded") != "" {
			http.NotFound(w, r)
			return
		}
		peers, err := net.DefaultResolver.LookupHost(r.Context(), dns)
		if err != nil || !slices.Contains(peers, ip.String()) {
			http.NotFound(w, r)
			return
		}
		target := &url.URL{Scheme: "http", Host: net.JoinHostPort(ip.String(), strconv.Itoa(local.Port))}
		proxy := httputil.ReverseProxy{Transport: peerTransport, Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(target)
			p.Out.Header.Set("X-Mcp-Owner-Forwarded", "1")
		}}
		proxy.ServeHTTP(w, r)
	})
}
