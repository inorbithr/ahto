package ui

import (
	"bytes"
	"encoding/json"
)

// Event is the progress event of RFC 0044, one JSON line each: {"event":"progress","v":1,...}.
// Fields are only added, never renamed or removed. A reader defaults a missing field and
// ignores an unknown one. A line holds counts and a scope without credentials, never a
// path from a repository or a secret. Total is absent until it is known.
type Event struct {
	Event  string `json:"event"`
	V      int    `json:"v"`
	Scope  string `json:"scope,omitempty"`
	Phase  string `json:"phase"`
	Done   int64  `json:"done"`
	Total  int64  `json:"total,omitempty"`
	Failed int64  `json:"failed"`
	Queued int64  `json:"queued"`
	Bytes  int64  `json:"bytes"`
	// Unit is "bytes" when Done and Total count bytes (a download); empty counts items.
	Unit   string `json:"unit,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// phaseEnd closes a phase: {"event":"phase_end","v":1,"phase":...,"status":"ok|warn|fail","took_ms":...}.
type phaseEnd struct {
	Event  string `json:"event"`
	V      int    `json:"v"`
	Scope  string `json:"scope,omitempty"`
	Phase  string `json:"phase"`
	Status string `json:"status"`
	TookMS int64  `json:"took_ms"`
}

// Decode reads one line of a progress stream. ok is false for a line that is not a
// progress event (a log line, a phase_end); unknown fields are ignored.
func Decode(line []byte) (e Event, ok bool) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 || line[0] != '{' || json.Unmarshal(line, &e) != nil {
		return Event{}, false
	}
	return e, e.Event == "progress"
}
