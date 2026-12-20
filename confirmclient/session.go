package confirmclient

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ManagedHTTP serves one runtime's delegated MCP traffic. The SDK validates
// the session owner on every request, including elicitation responses.
func ManagedHTTP(server *mcp.Server, bearer string) http.Handler {
	verify := func(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
		if len(bearer) < 32 || subtle.ConstantTimeCompare([]byte(token), []byte(bearer)) != 1 {
			return nil, auth.ErrInvalidToken
		}
		return &auth.TokenInfo{UserID: fmt.Sprintf("%x", sha256.Sum256([]byte(token)))}, nil
	}
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{SessionTimeout: 5 * time.Minute})
	authenticated := auth.RequireBearerToken(verify, &auth.RequireBearerTokenOptions{AllowMissingExpiration: true})(handler)
	// This is a runtime-to-service endpoint with no trusted browser origins.
	// Check GET (the server-initiated event stream) as well as POST and DELETE.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.Header.Values("Origin")) != 0 {
			http.Error(w, "browser origin denied", http.StatusForbidden)
			return
		}
		authenticated.ServeHTTP(w, r)
	})
}

// Elicitor is implemented by the SDK's *mcp.ServerSession.
type Elicitor interface {
	Elicit(context.Context, *mcp.ElicitParams) (*mcp.ElicitResult, error)
}

type sessionKey struct{}
type requestSession struct{ Elicitor }

// WithSession binds the incoming tools/call's session for the duration of the call.
func WithSession(ctx context.Context, session Elicitor) context.Context {
	return context.WithValue(ctx, sessionKey{}, requestSession{session})
}

func elicit(ctx context.Context, params *mcp.ElicitParams) error {
	s, _ := ctx.Value(sessionKey{}).(requestSession)
	if ss, ok := s.Elicitor.(*mcp.ServerSession); s.Elicitor == nil || (ok && ss == nil) {
		return errRemote
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	result, err := s.Elicit(ctx, params)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	// SDK errors can include raw response content. Never pass these to the model.
	if err != nil || result == nil {
		return errRemote
	}
	switch result.Action {
	case "decline":
		return ErrDeclined
	case "accept":
		if params.Mode == "url" && result.Content == nil {
			return nil
		}
		if params.Mode == "form" && len(result.Content) == 1 && result.Content["approve"] == true {
			return nil
		}
	}
	return errRemote
}
