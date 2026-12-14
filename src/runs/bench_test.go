package runs

import "testing"

// BenchmarkCreate is the run start's row: one insert of the run and its first event.
func BenchmarkCreate(b *testing.B) {
	st, _ := openStore(b)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := st.Create(b.Context(), New{Agent: "bench"}); err != nil {
			b.Fatal(err)
		}
	}
}
