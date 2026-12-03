package objstore

import "testing"

func TestPartSize(t *testing.T) {
	c := &Client{}
	const gib = int64(1) << 30
	cases := []struct {
		name    string
		size    int64
		want    int64 // 0: only check the limits
		wantErr bool
	}{
		{"kernel lake, 33 GB", 33 * gib, DefaultPartSize, false},
		{"625 GiB is the 64 MiB cap", 625 * gib, DefaultPartSize, false},
		{"2 TiB grows the part", 2048 * gib, 0, false},
		{"5 TiB, the object limit", MaxObject, 0, false},
		{"over 5 TiB", MaxObject + 1, 0, true},
	}
	for _, tc := range cases {
		ps, err := c.partSize(tc.size)
		if (err != nil) != tc.wantErr {
			t.Fatalf("%s: err = %v", tc.name, err)
		}
		if err != nil {
			continue
		}
		if tc.want != 0 && ps != tc.want {
			t.Errorf("%s: part = %d, want %d", tc.name, ps, tc.want)
		}
		if ps < MinPartSize || ps > MaxPartSize || (tc.size+ps-1)/ps > MaxParts || ps%(1<<20) != 0 {
			t.Errorf("%s: part %d breaks the S3 limits", tc.name, ps)
		}
	}
	if _, err := (&Client{PartSize: 1 << 20}).partSize(1); err == nil {
		t.Error("a 1 MiB part is under the 5 MiB minimum")
	}
}

func TestQuerySorted(t *testing.T) {
	if got := query("uploadId", "a b", "partNumber", "2"); got != "partNumber=2&uploadId=a%20b" {
		t.Errorf("query = %q", got)
	}
	if got := query("uploads", ""); got != "uploads=" {
		t.Errorf("query = %q", got)
	}
}
