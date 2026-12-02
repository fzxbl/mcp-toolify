package confirm

import (
	"context"
	"errors"
	"testing"
	"time"
)

// newTestConfirmer 返回使用假 sender 的确认器；sent 接收发卡时的 token。
func newTestConfirmer(timeout time.Duration, sendErr error) (*feishuConfirmer, *waiters, chan string) {
	w := newWaiters()
	sent := make(chan string, 1)
	return &feishuConfirmer{
		w:            w,
		identityType: "open_id",
		timeout:      timeout,
		send: func(ctx context.Context, token string, op Operation) error {
			sent <- token
			return sendErr
		},
	}, w, sent
}

func TestFeishuConfirmer(t *testing.T) {
	op := Operation{Tool: "t", Requester: "ou_x"}

	t.Run("approved", func(t *testing.T) {
		c, w, sent := newTestConfirmer(5*time.Second, nil)
		go func() {
			tok := <-sent
			w.deliver(tok, Decision{Approved: true, Operator: "ou_x", Kind: "approved"})
		}()
		d, err := c.Confirm(context.Background(), op)
		if err != nil || !d.Approved || d.Kind != "approved" || d.Token == "" {
			t.Fatalf("got %+v err=%v", d, err)
		}
		if _, ok := w.resolve(d.Token); ok {
			t.Fatal("entry not cleaned")
		}
	})

	t.Run("rejected", func(t *testing.T) {
		c, w, sent := newTestConfirmer(5*time.Second, nil)
		go func() {
			tok := <-sent
			w.deliver(tok, Decision{Approved: false, Kind: "rejected"})
		}()
		d, err := c.Confirm(context.Background(), op)
		if err != nil || d.Approved || d.Kind != "rejected" {
			t.Fatalf("got %+v err=%v", d, err)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		c, w, _ := newTestConfirmer(20*time.Millisecond, nil)
		d, err := c.Confirm(context.Background(), op)
		if err != nil || d.Approved || d.Kind != "timeout" || d.Token == "" {
			t.Fatalf("got %+v err=%v", d, err)
		}
		if _, ok := w.resolve(d.Token); ok {
			t.Fatal("entry not cleaned")
		}
	})

	t.Run("ctx cancelled", func(t *testing.T) {
		c, w, sent := newTestConfirmer(5*time.Second, nil)
		ctx, cancel := context.WithCancel(context.Background())
		var tok string
		go func() {
			tok = <-sent
			cancel()
		}()
		d, err := c.Confirm(ctx, op)
		if err == nil || d.Approved {
			t.Fatalf("got %+v err=%v", d, err)
		}
		if _, ok := w.resolve(d.Token); ok {
			t.Fatal("entry not cleaned")
		}
		_ = tok
	})

	t.Run("send error", func(t *testing.T) {
		c, w, _ := newTestConfirmer(5*time.Second, errors.New("boom"))
		d, err := c.Confirm(context.Background(), op)
		if err == nil || d.Approved || d.Kind != "rejected" {
			t.Fatalf("got %+v err=%v", d, err)
		}
		if _, ok := w.resolve(d.Token); ok {
			t.Fatal("entry not cleaned")
		}
	})
}
