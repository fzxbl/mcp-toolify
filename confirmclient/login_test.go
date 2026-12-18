package confirmclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type elicitFunc func(context.Context, *mcp.ElicitParams) (*mcp.ElicitResult, error)

func (f elicitFunc) Elicit(ctx context.Context, p *mcp.ElicitParams) (*mcp.ElicitResult, error) {
	return f(ctx, p)
}

func TestManagedTransportRejectsBrowserOrigins(t *testing.T) {
	handler := ManagedHTTP(mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil), strings.Repeat("x", 32))
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
		req := httptest.NewRequest(method, "/mcp", nil)
		req.Header.Set("Origin", "https://untrusted.example")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s returned %d", method, w.Code)
		}
	}
}

func TestLoginProtocol(t *testing.T) {
	d := &Delegation{claims: Claims{TenantKey: "tenant", SenderTenantKey: "tenant", UserID: "alice", Exp: time.Now().Add(2 * time.Minute).Unix()}}
	const link = "https://signin.volcengine.com/authorize/oauth/device?user_code=example"
	ids := map[string]bool{}
	for _, tc := range []struct {
		action string
		want   error
	}{
		{"accept", nil},
		{"decline", ErrDeclined},
		{"cancel", errRemote},
		{"CONFIRMED", errRemote},
	} {
		ctx := WithSession(t.Context(), elicitFunc(func(ctx context.Context, p *mcp.ElicitParams) (*mcp.ElicitResult, error) {
			deadline, ok := ctx.Deadline()
			if !ok || deadline.After(d.Deadline()) || p.Mode != "url" || p.URL != link || p.RequestedSchema != nil ||
				p.Message == "" || strings.Contains(p.Message, "user_code") || len(p.ElicitationID) != 32 || ids[p.ElicitationID] {
				t.Fatal("invalid login request")
			}
			ids[p.ElicitationID] = true
			return &mcp.ElicitResult{Action: tc.action}, nil
		}))
		if err := d.ElicitURL(ctx, link); !errors.Is(err, tc.want) {
			t.Fatalf("%s: %v", tc.action, err)
		}
	}
	if len(ids) != 4 {
		t.Fatal("missing elicitation")
	}
	for _, unsafe := range []string{"http://signin.example.org", "https://u:p@signin.example.org", "https://signin.example.org/#token", "https://"} {
		if err := d.ElicitURL(t.Context(), unsafe); !errors.Is(err, errInvalid) {
			t.Fatalf("unsafe login link accepted: %q", unsafe)
		}
	}
	for _, ctx := range []context.Context{t.Context(), WithSession(t.Context(), nil), WithSession(t.Context(), (*mcp.ServerSession)(nil))} {
		if err := d.ElicitURL(ctx, link); !errors.Is(err, errRemote) {
			t.Fatal("missing MCP session accepted")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	ctx = WithSession(ctx, elicitFunc(func(context.Context, *mcp.ElicitParams) (*mcp.ElicitResult, error) {
		cancel()
		return &mcp.ElicitResult{Action: "accept"}, nil
	}))
	if err := d.ElicitURL(ctx, link); !errors.Is(err, context.Canceled) {
		t.Fatal("late accept allowed")
	}
}

func TestCloudIdentityRequiresSameTenant(t *testing.T) {
	d := &Delegation{claims: Claims{TenantKey: "entry", UserID: "alice"}}
	for _, sender := range []string{"", "other"} {
		d.claims.SenderTenantKey = sender
		if d.LocalUserID() != "" {
			t.Fatal("foreign or missing tenant accepted")
		}
		if err := d.ElicitURL(t.Context(), "https://example.com"); !errors.Is(err, errInvalid) {
			t.Fatal("unexpected identity outcome")
		}
	}
	d.claims.SenderTenantKey = "entry"
	if d.LocalUserID() != "alice" {
		t.Fatal("missing local user")
	}
}

func TestURLElicitationNegotiation(t *testing.T) {
	const link = "https://signin.example.org/device?user_code=123"
	d := &Delegation{claims: Claims{TenantKey: "tenant", SenderTenantKey: "tenant", UserID: "alice", Exp: time.Now().Add(time.Minute).Unix()}}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	mcp.AddTool(s, &mcp.Tool{Name: "login"}, func(ctx context.Context, req *mcp.CallToolRequest, in struct{}) (*mcp.CallToolResult, any, error) {
		return nil, "", d.ElicitURL(WithSession(ctx, req.Session), link)
	})
	for _, supported := range []bool{true, false} {
		server, client := mcp.NewInMemoryTransports()
		ss, err := s.Connect(ctx, server, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer ss.Close()
		opts := &mcp.ClientOptions{
			ElicitationHandler: func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
				if !supported || req.Params.URL != link || req.Params.Mode != "url" || req.Params.ElicitationID == "" {
					t.Error("unexpected URL elicitation")
				}
				return &mcp.ElicitResult{Action: "accept"}, nil
			},
		}
		if supported {
			opts.Capabilities = &mcp.ClientCapabilities{Elicitation: &mcp.ElicitationCapabilities{URL: &mcp.URLElicitationCapabilities{}}}
		}
		c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, opts)
		cs, err := c.Connect(ctx, client, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
		if err != nil {
			t.Fatal(err)
		}
		defer cs.Close()
		result, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "login"})
		if err != nil || result.IsError == supported {
			t.Fatalf("url supported=%t, result=%v, err=%v", supported, result, err)
		}
	}
}
