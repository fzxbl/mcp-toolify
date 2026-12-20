package confirmclient

import (
	"context"
	"errors"
	"regexp"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var (
	ErrDeclined = errors.New("confirmation declined")
	errRemote   = errors.New("MCP 客户端不支持确认或返回的决定无效")
	idPattern   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
)

// RequestApproval accepts only an explicit boolean approval on this tools/call's session.
func RequestApproval(ctx context.Context, timeout time.Duration, message string) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return elicit(ctx, &mcp.ElicitParams{
		Mode: "form", Message: message,
		RequestedSchema: map[string]any{
			"type": "object", "required": []string{"approve"},
			"properties": map[string]any{"approve": map[string]any{"type": "boolean"}},
		},
	})
}

func (d *Delegation) Confirm(ctx context.Context, timeout time.Duration) error {
	if d == nil || len(d.args) > 8192 || !idPattern.MatchString(d.OperationID()) || len(d.Tool()) > 128 || !time.Now().Before(d.Deadline()) {
		return errInvalid
	}
	ctx, cancel := context.WithDeadline(ctx, d.Deadline())
	defer cancel()
	if err := RequestApproval(ctx, timeout, "请确认是否执行 "+d.Tool()); err != nil {
		return err
	}
	// The Agent reserves operations across replicas. Reject duplicate delivery locally, too.
	if !time.Now().Before(d.Deadline()) || d.consumed == nil {
		return errInvalid
	}
	id, seen := d.OperationID(), d.consumed
	if _, duplicate := seen.LoadOrStore(id, true); duplicate {
		return errInvalid
	}
	time.AfterFunc(time.Until(d.Deadline()), func() { seen.Delete(id) })
	return ctx.Err()
}
