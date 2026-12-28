package push

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/identity"
)

func TestTicketStoreOneTimeAndExpiry(t *testing.T) {
	store := NewTicketStore(time.Minute)
	base := time.Now()
	store.now = func() time.Time { return base }
	principal := identity.Principal{UserID: 9, Username: "alice", Domain: "example.com"}

	token, expires, err := store.Issue(principal)
	if err != nil {
		t.Fatal(err)
	}
	if token == "" || !expires.Equal(base.Add(time.Minute)) {
		t.Fatalf("unexpected ticket: token=%q expires=%v", token, expires)
	}
	got, ok := store.Consume(token)
	if !ok || got.UserID != 9 || got.Domain != "example.com" {
		t.Fatalf("consume = %+v, %v", got, ok)
	}
	if _, ok := store.Consume(token); ok {
		t.Fatal("ticket consumed twice")
	}

	expired, _, err := store.Issue(principal)
	if err != nil {
		t.Fatal(err)
	}
	base = base.Add(2 * time.Minute)
	if _, ok := store.Consume(expired); ok {
		t.Fatal("expired ticket accepted")
	}
}

func TestTicketStoreConcurrentConsume(t *testing.T) {
	store := NewTicketStore(time.Minute)
	token, _, err := store.Issue(identity.Principal{UserID: 1})
	if err != nil {
		t.Fatal(err)
	}
	var okCount atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, ok := store.Consume(token); ok {
				okCount.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := okCount.Load(); got != 1 {
		t.Fatalf("successful consumes = %d, want 1", got)
	}
}
