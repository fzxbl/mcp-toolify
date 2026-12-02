package confirm

import (
	"sync"
	"time"
)

// Decision 是一次人工确认的结果。Kind 取值 "approved"、"rejected"、"timeout"。
type Decision struct {
	Approved  bool
	Operator  string
	Kind      string
	Token     string
	DecidedAt time.Time
}

type waiter struct {
	requester string
	ch        chan Decision
}

// waiters 是进程内按确认 token 索引的等待表。
type waiters struct {
	mu sync.Mutex
	m  map[string]*waiter
}

func newWaiters() *waiters {
	return &waiters{m: make(map[string]*waiter)}
}

// register 登记 token 并返回缓冲为 1 的决策通道；cancel 从表中删除该 token。
func (w *waiters) register(token, requester string) (<-chan Decision, func()) {
	ch := make(chan Decision, 1)
	w.mu.Lock()
	w.m[token] = &waiter{requester: requester, ch: ch}
	w.mu.Unlock()
	return ch, func() {
		w.mu.Lock()
		delete(w.m, token)
		w.mu.Unlock()
	}
}

// resolve 返回 token 登记时的请求人。
func (w *waiters) resolve(token string) (string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	e, ok := w.m[token]
	if !ok {
		return "", false
	}
	return e.requester, true
}

// deliver 非阻塞地向 token 的通道投递决策；token 不在表中返回 false。
func (w *waiters) deliver(token string, d Decision) bool {
	w.mu.Lock()
	e, ok := w.m[token]
	w.mu.Unlock()
	if !ok {
		return false
	}
	select {
	case e.ch <- d:
	default:
	}
	return true
}
