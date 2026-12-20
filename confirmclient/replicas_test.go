package confirmclient

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRouteSessions(t *testing.T) {
	t.Setenv("MCP_PEER_DNS", "localhost")
	t.Setenv("MCP_POD_IP", "127.0.0.1")
	id := SessionID()
	peer := httptest.NewServer(RouteSessions(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Mcp-Session-Id") != id || r.Header.Get("X-Mcp-Owner-Forwarded") == "" {
			t.Error("lost session")
		}
		w.WriteHeader(204)
	})))
	defer peer.Close()
	t.Setenv("MCP_POD_IP", "127.0.0.2")
	h := RouteSessions(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(201) }))
	for session, want := range map[string]int{id: 204, SessionID(): 201, "192.0.2.1_abc": 404, "": 201} {
		r := httptest.NewRequest("POST", "/mcp", nil)
		r.Header.Set("Mcp-Session-Id", session)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, peer.Listener.Addr().(*net.TCPAddr))))
		if w.Code != want {
			t.Fatalf("session %s got %d, want %d", session, w.Code, want)
		}
	}
}
