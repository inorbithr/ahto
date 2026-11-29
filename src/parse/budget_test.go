package parse

import (
	"context"
	"testing"
	"time"
)

// TestBudget checks the bound on source bytes in flight: small files share it, a file
// larger than the whole budget weighs the budget and waits till every other is written,
// and a cancelled wait returns.
func TestBudget(t *testing.T) {
	ctx := context.Background()
	b := newBudget(1 << 20)
	small, err := b.take(ctx, 1000)
	if err != nil || small != 1000 {
		t.Fatalf("take 1000 = %d, %v", small, err)
	}
	if w, err := b.take(ctx, 0); err != nil || w != 1 {
		t.Fatalf("an empty file weighs %d, %v; want 1", w, err)
	}
	b.release(1)

	got := make(chan int64)
	go func() {
		w, _ := b.take(ctx, 64<<20)
		got <- w
	}()
	select {
	case <-got:
		t.Fatal("a file larger than the budget ran beside another")
	case <-time.After(50 * time.Millisecond):
	}
	b.release(small)
	if w := <-got; w != 1<<20 {
		t.Fatalf("a file larger than the budget weighs %d, want %d", w, 1<<20)
	}

	cctx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if _, err := b.take(cctx, 1); err == nil {
		t.Fatal("take with the budget used up and the context done returned no error")
	}
	b.release(1 << 20)
	if w, err := b.take(ctx, 1<<20); err != nil || w != 1<<20 {
		t.Fatalf("after every release the whole budget = %d, %v", w, err)
	}
}
