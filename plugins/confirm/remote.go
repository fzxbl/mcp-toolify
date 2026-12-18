package confirm

import (
	"context"
	"errors"
	"time"

	"github.com/fzxbl/mcp-toolify/runtime"
)

type delegatedConfirmer struct {
	call    *runtime.Call
	timeout time.Duration
}

func (c delegatedConfirmer) Confirm(ctx context.Context, op Operation) (Decision, error) {
	d := runtime.DelegationFromContext(ctx)
	if d == nil {
		return Decision{}, errors.New("缺少 A2A 委托")
	}
	id, err := d.Claim(ctx, c.timeout, func() bool { return d.Matches(c.call) })
	if err != nil {
		if errors.Is(err, runtime.ErrConfirmationDeclined) {
			err = nil
		}
		return Decision{Token: id, Kind: "rejected"}, err
	}
	return Decision{Token: id, Kind: "approved", Approved: true, Operator: op.Requester}, nil
}
