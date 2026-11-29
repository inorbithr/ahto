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
