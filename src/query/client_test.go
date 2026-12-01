package query

import (
	"testing"

	"github.com/inorbithr/ahto/src/lake"
)

// Every lake column of text or bytes is classified for the client's views: free text,
// a raw person, or plain. A new column fails here until it is.
func TestClientColumns(t *testing.T) {
	for _, tb := range lake.Tables {
		cols, err := lake.Columns(tb)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range cols {
			if plainType.MatchString(c.Type) || emailColumn(c.Name, c.Type) {
				continue
			}
			if n := btoi(textColumns[c.Name]) + btoi(personRaw[c.Name]) + btoi(plainColumns[c.Name]); n != 1 {
				t.Errorf("%s.%s (%s) is in %d of textColumns, personRaw and plainColumns, want 1", tb, c.Name, c.Type, n)
			}
		}
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

func TestHalfMemory(t *testing.T) {
	for in, want := range map[string]string{"50%": "25%", "4GB": "2GB", "3 GiB": "1.5GiB", "": "", "max": "max"} {
		if got := halfMemory(in); got != want {
			t.Errorf("halfMemory(%q) = %q, want %q", in, got, want)
		}
	}
}
