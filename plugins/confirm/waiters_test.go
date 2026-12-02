package confirm

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestWaiters(t *testing.T) {
	t.Run("register then resolve", func(t *testing.T) {
		w := newWaiters()
		_, cancel := w.register("tok", "alice")
		defer cancel()
		req, ok := w.resolve("tok")
		if !ok || req != "alice" {
			t.Fatalf("resolve = %q,%v", req, ok)
		}
	})

	t.Run("deliver hits", func(t *testing.T) {
		w := newWaiters()
		ch, cancel := w.register("tok", "alice")
		defer cancel()
		want := Decision{Approved: true, Operator: "bob", Kind: "approved", Token: "tok", DecidedAt: time.Now()}
		if !w.deliver("tok", want) {
			t.Fatal("deliver ok=false")
		}
		select {
		case got := <-ch:
			if got != want {
				t.Fatalf("got %+v want %+v", got, want)
			}
		default:
			t.Fatal("no decision received")
		}
	})

	t.Run("cancel removes entry", func(t *testing.T) {
		w := newWaiters()
		_, cancel := w.register("tok", "alice")
		cancel()
		if _, ok := w.resolve("tok"); ok {
			t.Fatal("resolve ok after cancel")
		}
		if w.deliver("tok", Decision{}) {
			t.Fatal("deliver ok after cancel")
		}
	})

	t.Run("deliver unknown token", func(t *testing.T) {
		w := newWaiters()
		if w.deliver("nope", Decision{}) {
			t.Fatal("deliver ok for unknown token")
		}
	})

	t.Run("concurrent", func(t *testing.T) {
		w := newWaiters()
		var wg sync.WaitGroup
		for i := 0; i < 100; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				tok := fmt.Sprintf("t%d", i)
				ch, cancel := w.register(tok, "r")
				defer cancel()
				if !w.deliver(tok, Decision{Token: tok, Kind: "approved"}) {
					t.Errorf("deliver %s failed", tok)
					return
				}
				if d := <-ch; d.Token != tok {
					t.Errorf("got %s want %s", d.Token, tok)
				}
			}(i)
		}
		wg.Wait()
	})

	t.Run("deliver does not block", func(t *testing.T) {
		w := newWaiters()
		_, cancel := w.register("tok", "alice")
		defer cancel()
		done := make(chan struct{})
		go func() {
			w.deliver("tok", Decision{Kind: "approved"})
			w.deliver("tok", Decision{Kind: "rejected"}) // buffer full, must still return
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("deliver blocked")
		}
	})
}
