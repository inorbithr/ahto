package runs

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/internal/ulid"
)

// Decision is one row of the decisions table (atlas/rfc/0039-typed-decisions.md): a call
// of the decide service. It holds hashes of the state and of the question names, never the
// state itself.
type Decision struct {
	ID            string
	At            time.Time
	Caller        string
	Provider      string
	Model         string
	QuestionsHash string
	StateHash     string
	Answers       string // JSON, by question name
	LatencyMS     int64
	Abstained     bool // any answer abstained
}

// Hash is the sha256 of s in hex: how the table names a state without keeping it.
func Hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// QuestionsHash is Hash of the sorted question names, one per line.
func QuestionsHash(names []string) string {
	return Hash(strings.Join(slices.Sorted(slices.Values(names)), "\n"))
}

// AddDecision records a decision. A zero ID and At take a new ULID and the clock. It
// returns the row as written.
func (st *Store) AddDecision(ctx context.Context, d Decision) (Decision, error) {
	if d.Provider == "" || d.StateHash == "" || d.QuestionsHash == "" {
		return Decision{}, errors.New("runs: a decision needs a provider and the hashes of its state and questions")
	}
	if d.At.IsZero() {
		d.At = st.now()
	}
	d.At = stamp(func() time.Time { return d.At })
	if d.ID == "" {
		d.ID = ulid.New(d.At)
	}
	err := st.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO decisions (id, decided_at, caller, provider, model, questions_hash, state_hash, answers, latency_ms, abstained)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			d.ID, d.At, d.Caller, d.Provider, d.Model, d.QuestionsHash, d.StateHash, d.Answers, d.LatencyMS, d.Abstained)
		return err
	})
	return d, err
}
