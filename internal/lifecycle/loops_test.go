package lifecycle

import (
	"testing"
	"time"
)

func TestLoopGroupZeroValueAndWait(t *testing.T) {
	var g LoopGroup
	if !g.Wait(time.Second) {
		t.Fatal("empty group should be idle")
	}
	release := make(chan struct{})
	g.Go(func() { <-release })
	if g.Active() != 1 {
		t.Fatalf("active=%d", g.Active())
	}
	if g.Wait(20 * time.Millisecond) {
		t.Fatal("wait should time out while loop is active")
	}
	if g.Active() != 1 {
		t.Fatalf("active after timeout=%d", g.Active())
	}
	close(release)
	if !g.Wait(time.Second) {
		t.Fatal("group did not become idle after release")
	}
	if g.Active() != 0 {
		t.Fatalf("active after release=%d", g.Active())
	}
}

func TestLoopGroupCompletesAndCanReuse(t *testing.T) {
	var g LoopGroup
	done := make(chan struct{})
	g.Go(func() { close(done) })
	if !g.Wait(time.Second) {
		t.Fatal("group did not finish")
	}
	select {
	case <-done:
	default:
		t.Fatal("done channel not closed")
	}
	if g.Active() != 0 {
		t.Fatalf("active=%d", g.Active())
	}
	g.Go(func() {})
	if !g.Wait(time.Second) {
		t.Fatal("second loop did not finish")
	}
}
