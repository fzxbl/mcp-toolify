package confirm

import (
	"context"
	"time"

	"github.com/fzxbl/mcp-toolify/runtime"
)

// Confirmer 阻塞当前调用直到人工做出决定。失败时一律拒绝（fail closed）。
type Confirmer interface {
	Confirm(ctx context.Context, op Operation) (Decision, error)
}

// feishuConfirmer 通过飞书卡片完成确认。
//
// send 负责发出确认卡。生产环境中 Install 应将其设为 feishuClient 的闭包：
//
//	func(ctx context.Context, token string, op Operation) error {
//	    return fs.SendConfirmCard(ctx, identityType, op.Requester, token, op, sec.ns)
//	}
type feishuConfirmer struct {
	w            *waiters
	identityType string
	timeout      time.Duration
	send         func(ctx context.Context, token string, op Operation) error
}

func (c *feishuConfirmer) Confirm(ctx context.Context, op Operation) (Decision, error) {
	token := runtime.NewOwnedID()
	ch, cancel := c.w.register(token, op.Requester)
	defer cancel()

	if err := c.send(ctx, token, op); err != nil {
		return Decision{Approved: false, Kind: "rejected", Token: token, DecidedAt: time.Now()}, err
	}

	timer := time.NewTimer(c.timeout)
	defer timer.Stop()
	select {
	case d := <-ch:
		if d.Token == "" {
			d.Token = token
		}
		return d, nil
	case <-timer.C:
		return Decision{Approved: false, Kind: "timeout", Token: token, DecidedAt: time.Now()}, nil
	case <-ctx.Done():
		return Decision{Approved: false, Kind: "rejected", Token: token, DecidedAt: time.Now()}, ctx.Err()
	}
}
