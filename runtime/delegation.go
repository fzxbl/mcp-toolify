package runtime

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/fzxbl/mcp-toolify/confirmclient"
)

const delegationKey = confirmclient.MetaKey

const AuthorizationTool = confirmclient.AuthorizationTool

type Authorizations = confirmclient.Authorizations

var ErrConfirmationDeclined = confirmclient.ErrDeclined

// RequestApproval sends the form on the current tool call, bounded by its delegation.
func RequestApproval(ctx context.Context, timeout time.Duration, message string) error {
	if d := DelegationFromContext(ctx); d != nil {
		return d.Confirm(ctx, timeout)
	}
	return confirmclient.RequestApproval(ctx, timeout, message)
}

type A2AConfig = confirmclient.Config
type A2AScope = confirmclient.Scope
type delegator struct{ *confirmclient.Client }

func newDelegator(c A2AConfig, bearer string) (*delegator, error) {
	client, err := confirmclient.New(c, bearer)
	if err != nil {
		return nil, err
	}
	return &delegator{client}, nil
}

// Only the middleware can grant one invocation. Never forward the envelope to a tool.
type Delegation struct {
	*confirmclient.Delegation
	ready atomic.Bool
}

func (d *delegator) authenticate(c *Call) *Delegation {
	v, err := d.Verify(c.Tool, c.Args, c.RequestMeta)
	if err != nil || v == nil || c.Subject == nil {
		return nil
	}
	c.Args = v.Arguments()
	c.Subject = &Subject{Token: c.Subject.Token, ID: v.IdentityID()}
	c.RequestMeta = map[string]any{"identity_id": v.IdentityID(), "feishu_user_id": v.UserID(), "feishu_open_id": v.OpenID(), RequestMetaPurpose: c.Purpose()}
	return &Delegation{Delegation: v}
}

type delegationContext struct{}
type operationContext struct{}

// OperationID identifies the delegated operation without exposing a signing key or a delivery address.
func OperationID(ctx context.Context) string {
	id, _ := ctx.Value(operationContext{}).(string)
	return id
}

func DelegationFromContext(ctx context.Context) *Delegation {
	d, _ := ctx.Value(delegationContext{}).(*Delegation)
	return d
}

func (d *Delegation) Matches(c *Call) bool {
	return c.Subject != nil && d.Delegation.Matches(c.Tool, c.Subject.ID, c.Labels["capability"], c.Args)
}
func (d *Delegation) Permit() { d.ready.Store(true) }
