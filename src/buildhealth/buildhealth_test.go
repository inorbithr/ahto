package buildhealth

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestRecordCountsAndClassifies(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	l := &Log{Now: func() time.Time { return now }}
	spill := errors.New("Out of Memory Error: failed to offload data block of /var/secret/path: max_temp_directory_size 1.0 KiB")
	l.Record("search_index", "repo-a", spill)
	l.Record("search_index", "repo-a", spill)
	l.Record("search_index", "repo-b", nil)
	l.Record("warm_rust", "", errors.New("boom"))
	l.Record("warm_heads", "", errors.New("Out of Memory Error: x"))

	got := map[string]string{}
	for _, b := range l.Builds() {
		got[b.GetKind()+"/"+b.GetName()] = fmt.Sprintf("%d/%d/%s", b.GetFailuresSinceStart(), b.GetConsecutiveFailures(), b.GetLastOutcome())
	}
	want := map[string]string{
		"search_index/repo-a": "2/2/spill_cap", "search_index/repo-b": "0/0/ok",
		"warm_rust/": "1/1/other", "warm_heads/": "1/1/memory",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	l.Record("search_index", "repo-a", nil)
	for _, b := range l.Builds() {
		if b.GetName() == "repo-a" && (b.GetConsecutiveFailures() != 0 || b.GetFailuresSinceStart() != 2 || b.GetLastOk() == "" || b.GetLastFailure() == "") {
			t.Errorf("after a success: %+v", b)
		}
	}
	if total, hour := l.SpillCapHits(); total != 2 || hour != 2 {
		t.Errorf("spill hits = %d, %d, want 2, 2", total, hour)
	}
	now = now.Add(2 * time.Hour)
	if total, hour := l.SpillCapHits(); total != 2 || hour != 0 {
		t.Errorf("two hours later: %d, %d, want 2, 0", total, hour)
	}
}

func TestRecordIsBounded(t *testing.T) {
	var l Log
	for i := range MaxEntries + 50 {
		l.Record("search_index", fmt.Sprint(i), errors.New("x"))
	}
	if n := len(l.Builds()); n != MaxEntries {
		t.Errorf("%d entries, want %d", n, MaxEntries)
	}
	var nilLog *Log
	nilLog.Record("a", "b", errors.New("x")) // records nothing, never panics
	if nilLog.Builds() != nil {
		t.Error("a nil log has builds")
	}
}

// A repeat of a failure that Record counted shows on its entry but is not a second spill hit.
func TestRecordRepeatDoesNotCountASecondHit(t *testing.T) {
	var l Log
	spill := errors.New("max_temp_directory_size")
	l.Record("search_index", "r", spill)
	l.RecordRepeat("warm_search_indexes", "r", spill)
	if total, hour := l.SpillCapHits(); total != 1 || hour != 1 {
		t.Errorf("hits = %d, %d, want 1, 1", total, hour)
	}
	for _, b := range l.Builds() {
		if b.GetKind() == "warm_search_indexes" && (b.GetConsecutiveFailures() != 1 || b.GetLastOutcome() != OutcomeSpillCap) {
			t.Errorf("the repeat is not on its entry: %v", b)
		}
	}
}

func TestClassifiersAreOne(t *testing.T) {
	oom := errors.New("Out of Memory Error: x")
	if !IsOutOfMemory(oom) || IsOutOfMemory(nil) || IsSpillCap(oom) || Classify(oom) != OutcomeMemory {
		t.Error("out of memory is not classified as one")
	}
	// An error through the engine's SQLError has the kind in lower case (#1514's flake).
	if low := errors.New("out of memory error: could not allocate block of size 256.0 KiB"); !IsOutOfMemory(low) || Classify(low) != OutcomeMemory {
		t.Error("a lower-case out of memory error is not classified as one")
	}
	if !IsSpillCap(errors.New("max_temp_directory_size")) || IsSpillCap(nil) {
		t.Error("spill cap is not classified")
	}
}

// Past MaxEntries a new pair gets no entry, but its spill cap hit is still counted, and a
// pair that has an entry keeps being updated.
func TestRecordPastTheBoundStillCountsHits(t *testing.T) {
	var l Log
	for i := range MaxEntries {
		l.Record("warm_chain", fmt.Sprintf("r%d", i), nil)
	}
	spill := errors.New("max_temp_directory_size")
	l.Record("search_index", "one-too-many", spill)
	l.Record("search_index", "another", spill)
	l.Record("warm_chain", "r0", spill)
	if total, hour := l.SpillCapHits(); total != 3 || hour != 3 {
		t.Errorf("hits = %d, %d, want 3, 3 (a hit past the bound is lost)", total, hour)
	}
	builds := l.Builds()
	if len(builds) != MaxEntries {
		t.Errorf("%d entries, want the bound %d", len(builds), MaxEntries)
	}
	if b := builds[0]; b.GetName() != "r0" || b.GetConsecutiveFailures() != 1 {
		t.Errorf("an entry under the bound is not updated: %v", b)
	}
}
