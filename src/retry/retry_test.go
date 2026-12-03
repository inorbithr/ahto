package retry

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestDo(t *testing.T) {
	boom := errors.New("boom")
	var slept []time.Duration
	p := Policy{Attempts: 4, Sleep: func(d time.Duration) { slept = append(slept, d) }}

	n := 0
	err := p.Do(context.Background(), func() (bool, error) {
		if n++; n < 3 {
			return true, boom
		}
		return false, nil
	})
	if err != nil || n != 3 || len(slept) != 2 || slept[0] != Base || slept[1] != 2*Base {
		t.Fatalf("success on try 3: err=%v n=%d slept=%v", err, n, slept)
	}

	n = 0
	if err = p.Do(context.Background(), func() (bool, error) { n++; return true, boom }); !errors.Is(err, boom) || n != 4 {
		t.Fatalf("exhausted: err=%v n=%d", err, n)
	}

	n = 0
	if err = p.Do(context.Background(), func() (bool, error) { n++; return false, boom }); !errors.Is(err, boom) || n != 1 {
		t.Fatalf("permanent: err=%v n=%d", err, n)
	}

	ctx, cancel := context.WithCancel(context.Background())
	n = 0
	err = p.Do(ctx, func() (bool, error) { n++; cancel(); return true, boom })
	if !errors.Is(err, boom) || n != 1 {
		t.Fatalf("cancelled during a try: err=%v n=%d", err, n)
	}

	n = 0
	if err = (Policy{Sleep: func(time.Duration) {}}).Do(context.Background(), func() (bool, error) { n++; return true, boom }); err == nil || n != DefaultAttempts {
		t.Fatalf("default attempts: err=%v n=%d", err, n)
	}
}

// The pause doubles, is capped at Max, and a huge try count does not overflow the shift.
func TestPauseIsCapped(t *testing.T) {
	for try, want := range map[int]time.Duration{
		0: 0, 1: Base, 2: 2 * Base, 3: 4 * Base, 5: 16 * Base, 6: Max, 7: Max, 64: Max, 1 << 30: Max,
	} {
		if got := pause(try); got != want {
			t.Errorf("pause(%d) = %v, want %v", try, got, want)
		}
	}
	var slept []time.Duration
	p := Policy{Attempts: 9, Sleep: func(d time.Duration) { slept = append(slept, d) }}
	_ = p.Do(context.Background(), func() (bool, error) { return true, errors.New("x") })
	for _, d := range slept {
		if d > Max {
			t.Fatalf("slept %v, over the cap %v", d, Max)
		}
	}
	if slept[len(slept)-1] != Max {
		t.Fatalf("slept = %v, want the last pause at the cap", slept)
	}
}

// A context that ends during the pause stops the wait at once instead of sleeping it out.
func TestDoStopsDuringThePause(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	n := 0
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()
	start := time.Now()
	err := Policy{Attempts: 3}.Do(ctx, func() (bool, error) { n++; return true, errors.New("boom") })
	if !errors.Is(err, context.Canceled) || n != 1 {
		t.Fatalf("err=%v n=%d, want context.Canceled after one try", err, n)
	}
	if time.Since(start) >= Base {
		t.Fatalf("waited %v, the cancel should have cut the %v pause short", time.Since(start), Base)
	}
}
