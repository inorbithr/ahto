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
