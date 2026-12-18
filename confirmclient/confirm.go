package confirmclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"time"
)

var (
	errTransient = errors.New("带外确认服务连接中断")
	errRemote    = errors.New("带外确认服务暂不可用或返回的决定无效")
	idPattern    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	remoteClient = &http.Client{Transport: &http.Transport{IdleConnTimeout: time.Minute, MaxIdleConns: 32}, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
)

type confirmation struct {
	ConfirmationID, OperationID, Digest, Effect, State string
	ExpiresAt                                          time.Time
}

// The service atomically claims a decision. An ambiguous claim response must never be retried as an execution.
func exchange(ctx context.Context, d *Delegation, method, path string, body any) (confirmation, error) {
	record, err := exchangeOnce(ctx, d, method, path, body)
	if err != errTransient || (method != http.MethodGet && path != "") {
		return record, err
	}
	// Only creation (idempotent by operation ID) and long-poll reads are safe to repeat.
	select {
	case <-ctx.Done():
		return confirmation{}, ctx.Err()
	case <-time.After(150 * time.Millisecond):
		return exchangeOnce(ctx, d, method, path, body)
	}
}

func exchangeOnce(ctx context.Context, d *Delegation, method, path string, body any) (confirmation, error) {
	var out confirmation
	if err := d.call(ctx, method, "/v1/confirmations"+path, body, &out); err != nil {
		return out, err
	}
	if !idPattern.MatchString(out.ConfirmationID) || out.OperationID != d.OperationID() || out.Digest != d.Digest() || out.Effect != "EXECUTE" || !time.Now().Before(out.ExpiresAt) {
		return confirmation{}, errRemote
	}
	return out, nil
}

// Confirm blocks until the entry user has approved and the decision has
// been claimed. A rejection, cancellation or ambiguous claim is an error.
func (d *Delegation) Confirm(ctx context.Context, timeout time.Duration) error {
	_, err := d.Claim(ctx, timeout, nil)
	return err
}

// ErrDeclined means the intended user explicitly declined the operation.
var ErrDeclined = errors.New("confirmation declined")

// Claim also reports the opaque receipt for audit. The optional recheck is
// used by middleware whose call can be edited by another plugin.
func (d *Delegation) Claim(ctx context.Context, timeout time.Duration, recheck func() bool) (string, error) {
	valid := func() bool { return d != nil && time.Now().Before(d.Deadline()) && (recheck == nil || recheck()) }
	if !valid() || len(d.args) > 8192 || !idPattern.MatchString(d.OperationID()) || len(d.Tool()) > 128 {
		return "", errInvalid
	}
	ctx, stop := context.WithTimeout(ctx, timeout)
	defer stop()
	ctx, cancel := context.WithDeadline(ctx, d.Deadline())
	defer cancel()
	binding := map[string]string{"operationId": d.OperationID(), "digest": d.Digest()}
	record, err := exchange(ctx, d, http.MethodPost, "", map[string]any{
		"operationId": d.OperationID(), "digest": d.Digest(), "templateId": "tool.arguments.v1",
		"effect": "EXECUTE", "fields": map[string]string{"tool": d.Tool(), "arguments": string(d.args)},
	})
	if err != nil {
		return "", err
	}
	id, expires := record.ConfirmationID, record.ExpiresAt
	path := "/" + id
	ctx, done := context.WithDeadline(ctx, expires)
	defer done()

	for record.State == "PENDING" {
		record, err = exchange(ctx, d, http.MethodGet, path+"?waitSeconds=25", nil)
		if ctx.Err() != nil {
			withdraw, release := context.WithTimeout(context.Background(), 2*time.Second)
			defer release()
			_, _ = exchange(withdraw, d, http.MethodPost, path+"/cancel", nil)
			return id, ctx.Err()
		}
		if err != nil || record.ConfirmationID != id || !record.ExpiresAt.Equal(expires) {
			return id, errRemote
		}
		if record.State == "PENDING" {
			select {
			case <-time.After(150 * time.Millisecond):
			case <-ctx.Done():
			}
		}
	}
	if record.State == "DECLINED" {
		return id, ErrDeclined
	}
	if record.State != "CONFIRMED" || ctx.Err() != nil || !valid() {
		return id, errRemote
	}
	record, err = exchange(ctx, d, http.MethodPost, path+"/claim", binding)
	if err != nil || ctx.Err() != nil || record.ConfirmationID != id || record.State != "CONFIRMED" || !record.ExpiresAt.Equal(expires) || !valid() {
		return id, errRemote
	}
	return id, nil
}

func (d *Delegation) call(ctx context.Context, method, path string, body, result any) error {
	var input io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return errRemote
		}
		input = bytes.NewReader(payload)
	}
	req, err := d.serviceRequest(ctx, method, path, input)
	if err != nil {
		return errRemote
	}
	res, err := remoteClient.Do(req)
	if err != nil {
		return errTransient
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500 {
		return errTransient
	}
	if res.StatusCode != http.StatusOK {
		return errRemote
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 16385))
	if err != nil {
		return errTransient
	}
	if len(raw) > 16384 || json.Unmarshal(raw, result) != nil {
		return errRemote
	}
	return nil
}
