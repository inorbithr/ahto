package selectlimits

import (
	"net/url"
	"testing"
	"time"
)

func TestParams(t *testing.T) {
	q := url.Values{"limit": {"5"}, "bad": {"x"}, "timeout": {"3s"}, "badt": {"soon"}}
	if n, err := IntParam(q, "limit"); n != 5 || err != nil {
		t.Errorf("limit: %d %v", n, err)
	}
	if n, err := IntParam(q, "absent"); n != 0 || err != nil {
		t.Errorf("absent: %d %v", n, err)
	}
	if _, err := IntParam(q, "bad"); err == nil {
		t.Error("a non-number passed")
	}
	if d, err := DurationParam(q, "timeout"); d != 3*time.Second || err != nil {
		t.Errorf("timeout: %s %v", d, err)
	}
	if _, err := DurationParam(q, "badt"); err == nil {
		t.Error("a non-duration passed")
	}
}
