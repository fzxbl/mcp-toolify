package confirmclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLoginProtocol(t *testing.T) {
	for _, tc := range []struct {
		name, provider, state string
		want                  error
	}{
		{"device", "ve", "APPROVED", nil},
		{"denied", "ve", "DECLINED", ErrDeclined},
		{"wrong id", "ve", "wrong", errRemote},
		{"oauth cannot use card approval", "aliyun", "APPROVED", errRemote},
		{"operation decision", "ve", "CONFIRMED", errRemote},
		{"redirect", "ve", "redirect", errRemote},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &Client{secret: strings.Repeat("s", 32)}
			d := &Delegation{claims: Claims{TenantKey: "tenant", SenderTenantKey: "tenant", UserID: "alice", Exp: time.Now().Add(2 * time.Minute).Unix()}, issuer: c, envelope: "test-only"}
			const link = "https://signin.volcengine.com/authorize/oauth/device?user_code=example"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-Confirm-Context") != d.envelope || r.Header.Get("Authorization") != "Bearer "+c.signature("confirm-service-v1") {
					t.Error("missing service authentication")
				}
				if r.URL.Path == interactions {
					var request struct {
						ID, Kind, Provider, URL string
						ExpiresAt               time.Time
					}
					if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&request) != nil || request.URL != link || len(request.ID) != 32 || request.Provider != tc.provider || request.Kind != "login" || request.ExpiresAt.After(d.Deadline()) {
						t.Error("invalid login request")
					}
					json.NewEncoder(w).Encode(response{request.ID, "PENDING"})
					return
				}
				id := strings.Split(strings.TrimPrefix(r.URL.Path, interactions+"/"), "/")[0]
				if r.URL.Path == interactions+"/"+id+"/finish" {
					var finish map[string]bool
					if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&finish) != nil || !finish["success"] || len(finish) != 1 {
						t.Error("invalid finish")
					}
					json.NewEncoder(w).Encode(response{id, "COMPLETED"})
					return
				}
				if r.Method != "GET" || r.URL.RawQuery != "waitSeconds=25" {
					t.Error("invalid wait request")
				}
				state := tc.state
				switch state {
				case "wrong":
					id, state = "another", "APPROVED"
				case "redirect":
					http.Redirect(w, r, "/forbidden", http.StatusFound)
					return
				}
				json.NewEncoder(w).Encode(response{id, state})
			}))
			defer server.Close()
			c.URL = server.URL
			login, err := d.BeginLogin(context.Background(), tc.provider, link)
			if err != nil {
				t.Fatal(err)
			}
			if err := login.Wait(context.Background()); !errors.Is(err, tc.want) {
				t.Fatal("unexpected wait outcome", err)
			}
			if tc.want == nil {
				if err := login.Finish(context.Background(), true); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestCloudIdentityRequiresSameTenant(t *testing.T) {
	d := &Delegation{claims: Claims{TenantKey: "entry", UserID: "alice"}}
	for _, sender := range []string{"", "other"} {
		d.claims.SenderTenantKey = sender
		if d.LocalUserID() != "" {
			t.Fatal("foreign or missing tenant accepted")
		}
		if _, err := d.BeginLogin(context.Background(), "ve", "https://example.com"); !errors.Is(err, errInvalid) {
			t.Fatal("unexpected identity outcome")
		}
	}
	d.claims.SenderTenantKey = "entry"
	if d.LocalUserID() != "alice" {
		t.Fatal("missing local user")
	}
}
