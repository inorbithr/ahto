package runs

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/internal/atomicfile"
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
	// Calibrated says the provider's probabilities are calibrated; the agent provider's are not.
	Calibrated bool
	// Outcomes is what really happened, JSON by question name; empty until RecordOutcome.
	Outcomes  string
	OutcomeAt time.Time // zero until RecordOutcome
}

// QuestionsHash is the sha256 of the sorted question names, one per line, in hex. The
// names are not secret (the answers are keyed by them); the hash only groups calls.
func QuestionsHash(names []string) string {
	h := sha256.Sum256([]byte(strings.Join(slices.Sorted(slices.Values(names)), "\n")))
	return hex.EncodeToString(h[:])
}

// keyName is the node-local key of the state hash, beside the run table.
const keyName = "decisions.key"

// loadKey reads the state-hash key in dir, or makes 32 random bytes there. The folder is
// this user's alone (duckdb.StoreFile.Private) and the file is 0600.
func loadKey(dir string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	b, err := root.ReadFile(keyName)
	if errors.Is(err, fs.ErrNotExist) {
		b = make([]byte, 32)
		if _, err = rand.Read(b); err != nil {
			return nil, err
		}
		if err = atomicfile.WriteOnce(root, keyName, b); errors.Is(err, fs.ErrExist) {
			b, err = root.ReadFile(keyName) // another writer won the race
		}
	}
	if err != nil {
		return nil, fmt.Errorf("runs: decision key: %w", err)
	}
	if len(b) != 32 {
		return nil, fmt.Errorf("runs: decision key %s is %d bytes, want 32", filepath.Join(dir, keyName), len(b))
	}
	return b, nil
}

// HashState names a state without keeping it: HMAC-SHA256 under the node's key, in hex.
// Without the key a guessable state cannot be confirmed by hashing guesses; with it, the
// same state always has the same hash, so repeats can be counted.
func (st *Store) HashState(state string) string {
	m := hmac.New(sha256.New, st.key)
	m.Write([]byte(state))
	return hex.EncodeToString(m.Sum(nil))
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
		_, err := tx.ExecContext(ctx, `INSERT INTO decisions (id, decided_at, caller, provider, model, questions_hash, state_hash, answers, latency_ms, abstained, calibrated)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			d.ID, d.At, d.Caller, d.Provider, d.Model, d.QuestionsHash, d.StateHash, d.Answers, d.LatencyMS, d.Abstained, d.Calibrated)
		return err
	})
	return d, err
}

// GetDecision is the decision with id, or ErrNotFound.
func (st *Store) GetDecision(ctx context.Context, id string) (Decision, error) {
	var d Decision
	var at sql.NullTime
	err := st.db.QueryRowContext(ctx, `SELECT id, decided_at, caller, provider, model, questions_hash, state_hash, answers, latency_ms, abstained,
		COALESCE(calibrated, false), COALESCE(outcomes, ''), outcome_at FROM decisions WHERE id = ?`, id).
		Scan(&d.ID, &d.At, &d.Caller, &d.Provider, &d.Model, &d.QuestionsHash, &d.StateHash, &d.Answers, &d.LatencyMS, &d.Abstained,
			&d.Calibrated, &d.Outcomes, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return Decision{}, fmt.Errorf("%w: decision %s", ErrNotFound, id)
	}
	d.OutcomeAt = at.Time
	return d, err
}

// SetOutcome records what really happened for the decision with id: outcomes is JSON by
// question name, and replaces any recorded before. It is ErrNotFound for an unknown id.
func (st *Store) SetOutcome(ctx context.Context, id, outcomes string) error {
	return st.write(ctx, func(tx *sql.Tx) error {
		var got string
		err := tx.QueryRowContext(ctx, `UPDATE decisions SET outcomes = ?, outcome_at = ? WHERE id = ? RETURNING id`, outcomes, st.now().UTC(), id).Scan(&got)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: decision %s", ErrNotFound, id)
		}
		return err
	})
}
