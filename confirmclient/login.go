package confirmclient

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/url"
	"time"
)

// Login is a short-lived interaction on the entry application. Neither the link
// nor any cloud credentials are retained here. Approval alone never authorizes a write.
type Login struct {
	d        *Delegation
	id       string
	provider string
	expires  time.Time
}

const interactions = "/v1/interactions"

type response struct {
	ID    string
	State string
}

func (d *Delegation) BeginLogin(ctx context.Context, provider, loginURL string) (*Login, error) {
	u, err := url.Parse(loginURL)
	if d == nil || d.LocalUserID() == "" || err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || len(loginURL) > 4096 || (provider != "ve" && provider != "aliyun") {
		return nil, errInvalid
	}
	expires := time.Now().Add(5 * time.Minute)
	if t, ok := ctx.Deadline(); ok && t.Before(expires) {
		expires = t
	}
	if t := d.Deadline(); t.Before(expires) {
		expires = t
	}
	if !time.Now().Before(expires) {
		return nil, errInvalid
	}
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return nil, errRemote
	}
	l := &Login{d, hex.EncodeToString(buf[:]), provider, expires}
	ctx, cancel := context.WithDeadline(ctx, expires)
	defer cancel()
	var out response
	err = d.call(ctx, http.MethodPost, interactions, map[string]any{"id": l.id, "kind": "login", "provider": provider, "url": loginURL, "expiresAt": expires.UTC()}, &out)
	if err != nil || out.ID != l.id || out.State != "PENDING" {
		return nil, errRemote
	}
	return l, nil
}

// Wait blocks the calling tool. For OAuth the independent
// provider callback must win; cancel Wait once it does.
func (l *Login) Wait(ctx context.Context) error {
	ctx, cancel := context.WithDeadline(ctx, l.expires)
	defer cancel()
	for {
		var out response
		err := l.d.call(ctx, http.MethodGet, interactions+"/"+l.id+"?waitSeconds=25", nil, &out)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || out.ID != l.id {
			return errRemote
		}
		switch out.State {
		case "DECLINED":
			return ErrDeclined
		case "APPROVED":
			if l.provider == "ve" {
				return nil
			}
			return errRemote
		case "PENDING":
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(150 * time.Millisecond):
			}
		default:
			return errRemote
		}
	}
}

// Finish closes the card after the provider has authenticated the user or
// the call has failed. A racing user rejection takes precedence over success.
func (l *Login) Finish(ctx context.Context, success bool) error {
	var out response
	err := l.d.call(ctx, http.MethodPost, interactions+"/"+l.id+"/finish", map[string]bool{"success": success}, &out)
	if err != nil || ctx.Err() != nil || out.ID != l.id {
		return errRemote
	}
	if out.State == "DECLINED" {
		return ErrDeclined
	}
	if (success && out.State == "COMPLETED" && time.Now().Before(l.expires)) || (!success && out.State == "CANCELED") {
		return nil
	}
	return errRemote
}
