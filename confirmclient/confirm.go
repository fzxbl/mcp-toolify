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

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var (
	// ErrDeclined means the intended user explicitly declined the operation.
	ErrDeclined  = errors.New("confirmation declined")
	errRemote    = errors.New("带外确认服务暂不可用或返回的决定无效")
	idPattern    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	remoteClient = &http.Client{Transport: &http.Transport{IdleConnTimeout: time.Minute, MaxIdleConns: 32}, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
)

type confirmation struct {
	ConfirmationID, OperationID, Digest, Effect, State string
	ExpiresAt                                          time.Time
}

// Confirm blocks until the entry user has approved and the decision has
// been claimed. A rejection, cancellation or ambiguous claim is an error.
func (d *Delegation) Confirm(ctx context.Context, timeout time.Duration) error {
	_, err := d.Claim(ctx, timeout, nil)
	return err
}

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
	err := elicit(ctx, &mcp.ElicitParams{
		Mode: "form", Message: "请确认是否执行 " + d.Tool(),
		RequestedSchema: map[string]any{
			"type": "object", "required": []string{"approve"},
			"properties": map[string]any{"approve": map[string]any{"type": "boolean"}},
		},
	})
	if err != nil {
		return "", err
	}
	if !valid() {
		return "", errInvalid
	}

	// An accepted form is not authority to execute. Redeem the independently
	// recorded decision exactly once, even when the response is ambiguous.
	binding := map[string]string{"operationId": d.OperationID(), "digest": d.Digest()}
	payload, err := json.Marshal(binding)
	if err != nil {
		return "", errRemote
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.issuer.URL+"/v1/confirmations/"+d.OperationID()+"/claim", bytes.NewReader(payload))
	if err != nil {
		return "", errRemote
	}
	req.Header.Set("X-Confirm-Context", d.envelope)
	req.Header.Set("Authorization", "Bearer "+d.issuer.signature("confirm-service-v1"))
	req.Header.Set("Content-Type", "application/json")
	res, err := remoteClient.Do(req)
	if err != nil {
		return "", errRemote
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", errRemote
	}
	var out confirmation
	raw, err := io.ReadAll(io.LimitReader(res.Body, 16385))
	if err != nil || len(raw) > 16384 || json.Unmarshal(raw, &out) != nil ||
		!idPattern.MatchString(out.ConfirmationID) || out.OperationID != d.OperationID() || out.Digest != d.Digest() ||
		out.Effect != "EXECUTE" || out.State != "CONFIRMED" || !time.Now().Before(out.ExpiresAt) || ctx.Err() != nil || !valid() {
		return "", errRemote
	}
	return out.ConfirmationID, nil
}
