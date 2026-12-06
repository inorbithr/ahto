package broadcast

import "testing"

func TestSignal(t *testing.T) {
	var s Signal
	c := s.C()
	select {
	case <-c:
		t.Fatal("closed before Notify")
	default:
	}
	s.Notify()
	<-c
	if s.C() == c {
		t.Fatal("C not replaced after Notify")
	}
}

func TestNotifyWithNoWaiterDoesNotAllocate(t *testing.T) {
	var s Signal
	if n := testing.AllocsPerRun(100, s.Notify); n != 0 {
		t.Fatalf("Notify with no waiter: %v allocs, want 0", n)
	}
	c := s.C()
	s.Notify()
	select {
	case <-c:
	default:
		t.Fatal("a channel taken before Notify is still open")
	}
	if s.C() == c {
		t.Fatal("C after Notify returned the closed channel")
	}
}
