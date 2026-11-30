package identity

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	// journalDir holds the node's own audit events, one file a UTC day.
	journalDir = "audit"
	// journalRate is the events a second the journal writes; past it, it counts them and
	// writes one audit.suppressed event with the count when the second is over.
	journalRate = 100
	// maxReason is the most bytes of a reason an event keeps.
	maxReason = 200
)

// record is one line of the journal: what this node did or refused, never a request's
// content. Prev is the hex SHA-256 of the line before, so a line changed or taken out
// breaks the chain. The chain is not signed: it shows tampering by anyone who cannot
// rewrite every later line, and no more.
type record struct {
	Seq        uint64    `json:"seq"`
	Time       time.Time `json:"time"`
	Action     string    `json:"action"`
	Person     string    `json:"person,omitempty"`
	Credential string    `json:"credential,omitempty"`
	Target     string    `json:"target,omitempty"`
	Outcome    string    `json:"outcome"`
	Reason     string    `json:"reason,omitempty"`
	Prev       string    `json:"prev"`
}

// journal is a node's audit events, appended and synced one line at a time to the file of
// the event's UTC day.
type journal struct {
	mu      sync.Mutex
	root    *os.Root // the audit folder
	f       *os.File // the day's file, open for appending
	day     string
	seq     uint64
	prev    [sha256.Size]byte
	last    time.Time // the newest event's time; times never go back
	window  int64     // the unix second the rate counts
	written int       // events written in window
	dropped int       // events past the rate since the last audit.suppressed

	// What index has read: the files, their rows, and where it stopped.
	names []string
	rows  []auditRow
	file  int
	off   int64
}

// openJournal opens the journal in root's audit folder, cutting a torn last line, and
// continues its sequence and chain.
func openJournal(root *os.Root) (*journal, error) {
	if err := root.Mkdir(journalDir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	ar, err := root.OpenRoot(journalDir)
	if err != nil {
		return nil, err
	}
	j := &journal{root: ar}
	if err := j.recover(); err != nil {
		_ = ar.Close()
		return nil, fmt.Errorf("identity: %s: %w", journalDir, err)
	}
	return j, nil
}

// days is the journal's files, oldest first.
func (j *journal) days() ([]string, error) { return dayFiles(j.root, ".log") }

// trim removes the files whose whole day is before cut, never the newest one, which is
// the one written. index starts over after it. A nil journal has none.
func (j *journal) trim(cut time.Time) error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return trim(j.root, ".log", cut)
}

// recover reads the newest file's last line, after cutting a line its write did not finish.
func (j *journal) recover() error {
	days, err := j.days()
	if err != nil || len(days) == 0 {
		return err
	}
	name := days[len(days)-1]
	b, err := j.root.ReadFile(name)
	if err != nil {
		return err
	}
	keep := bytes.LastIndexByte(b, '\n') + 1
	if keep < len(b) {
		f, err := j.root.OpenFile(name, os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		err = errors.Join(f.Truncate(int64(keep)), f.Sync(), f.Close())
		if err != nil {
			return err
		}
	}
	line := b[:keep]
	if len(line) == 0 {
		return nil
	}
	line = line[bytes.LastIndexByte(line[:len(line)-1], '\n')+1 : len(line)-1]
	var r record
	if err := json.Unmarshal(line, &r); err != nil {
		return fmt.Errorf("%s: the last line is not an event: %w", name, err)
	}
	j.seq, j.prev, j.last = r.Seq, sha256.Sum256(line), r.Time
	return nil
}

// note appends r at now, or counts it past the rate. A nil journal notes nothing.
func (j *journal) note(now time.Time, r record) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	t := now.UTC()
	if t.Before(j.last) {
		t = j.last
	}
	if sec := t.Unix(); sec != j.window {
		j.flush(t)
		j.window, j.written = sec, 0
	}
	if j.written >= journalRate {
		j.dropped++
		return
	}
	if j.write(t, r) == nil {
		j.written++
	}
}

// flush writes the count of events past the rate, if any.
func (j *journal) flush(t time.Time) {
	if j.dropped == 0 {
		return
	}
	if j.write(t, record{Action: "audit.suppressed", Target: strconv.Itoa(j.dropped), Outcome: "ok"}) == nil {
		j.dropped = 0
	}
}

// write appends one line in t's day file and syncs it.
func (j *journal) write(t time.Time, r record) error {
	if day := t.Format(time.DateOnly); day != j.day || j.f == nil {
		if j.f != nil {
			_ = j.f.Close()
			j.f = nil
		}
		f, err := j.root.OpenFile(day+".log", os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
		if err != nil {
			return err
		}
		j.f, j.day = f, day
	}
	r.Seq, r.Time, r.Prev = j.seq+1, t, hex.EncodeToString(j.prev[:])
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if _, err := j.f.Write(append(b, '\n')); err != nil {
		return err
	}
	if err := j.f.Sync(); err != nil {
		return err
	}
	j.seq, j.prev, j.last = r.Seq, sha256.Sum256(b), t
	return nil
}

// index reads the lines appended to the journal since the last call and returns every
// node row, oldest first, and the files they name. It starts over when a file before the
// one it reads was removed. A day's file only grows while it is the newest, as times never
// go back. A nil journal has no rows.
func (j *journal) index() ([]auditRow, []string, error) {
	if j == nil {
		return nil, nil, nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	days, err := j.days()
	if err != nil {
		return nil, nil, err
	}
	if len(days) < len(j.names) || !slices.Equal(days[:len(j.names)], j.names) {
		j.rows, j.file, j.off = nil, 0, 0
	}
	j.names = days
	for ; j.file < len(days); j.file, j.off = j.file+1, 0 {
		if err := j.scan(days[j.file]); err != nil {
			return nil, nil, err
		}
		if j.file == len(days)-1 {
			break
		}
	}
	return j.rows[:len(j.rows):len(j.rows)], j.names, nil
}

// scan reads name's whole lines from the offset index stopped at.
func (j *journal) scan(name string) error {
	f, err := j.root.Open(name)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Seek(j.off, io.SeekStart); err != nil {
		return err
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	for {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			return nil
		}
		line := b[:i]
		var r record
		if json.Unmarshal(line, &r) == nil {
			t := r.Time.Unix()
			if k := len(j.rows); k > 0 {
				t = max(t, j.rows[k-1].t)
			}
			j.rows = append(j.rows, auditRow{t: t, seq: r.Seq, action: r.Action, person: r.Person, day: j.file, at: j.off, n: i})
		}
		j.off += int64(i) + 1
		b = b[i+1:]
	}
}

// nodeEvent is the audit event of one journal line.
func nodeEvent(line []byte) (*identityv1.AuditEvent, error) {
	var r record
	if err := json.Unmarshal(line, &r); err != nil {
		return nil, err
	}
	h := sha256.Sum256(line)
	return &identityv1.AuditEvent{
		Seq: r.Seq, Time: stamp(r.Time), Action: r.Action, ActorPersonId: r.Person,
		ActorCredentialId: r.Credential, Target: r.Target, Outcome: outcomes[r.Outcome],
		Scope: identityv1.AuditEvent_SCOPE_NODE, EntryHash: h[:], Reason: r.Reason,
	}, nil
}

// close writes what the rate held back and lets go of the folder.
func (j *journal) close(now time.Time) error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	t := now.UTC()
	if t.Before(j.last) {
		t = j.last
	}
	j.flush(t)
	var err error
	if j.f != nil {
		err = j.f.Close()
	}
	return errors.Join(err, j.root.Close())
}

var outcomes = map[string]identityv1.AuditEvent_Outcome{
	"ok": identityv1.AuditEvent_OUTCOME_OK, "denied": identityv1.AuditEvent_OUTCOME_DENIED, "failed": identityv1.AuditEvent_OUTCOME_FAILED,
}

// outcome is how a call ended, as a record keeps it: ok, denied for a refusal by rights,
// failed otherwise, with the status code and message as the reason. The messages are this
// package's own; an error that is not a status keeps only its code.
func outcome(r *record, err error) {
	if err == nil {
		r.Outcome = "ok"
		return
	}
	r.Outcome = "failed"
	st, ok := status.FromError(err)
	if st.Code() == codes.PermissionDenied {
		r.Outcome = "denied"
	}
	r.Reason = st.Code().String()
	if ok {
		r.Reason += ": " + st.Message()
	}
	if len(r.Reason) > maxReason {
		r.Reason = strings.ToValidUTF8(r.Reason[:maxReason], "")
	}
}

// note journals one event of this node: what, by whom, on what, and how it ended.
func (s *Service) note(action, person, cred, target string, err error) {
	r := record{Action: action, Person: person, Credential: cred, Target: target}
	outcome(&r, err)
	s.journal.note(s.now(), r)
}

// Note journals one action another service of this gateway took for a person (the
// debugger's probes): what, by whom ("" for none), on what, and how it ended.
func (s *Service) Note(action, person, target string, err error) {
	s.note(action, person, "", target, err)
}

// noteSignIn journals a sign-in or a reauth. A session names its person, credential and
// itself; a refused one names who the grant or key showed, else the credential tried,
// when the log knows it. Never the code, the nonce, the signature or a secret.
func (s *Service) noteSignIn(action string, req *identityv1.VerifySignInRequest, person string, key []byte, resp *identityv1.VerifySignInResponse, err error) {
	if ss := resp.GetSession(); ss != nil {
		s.note(action, resp.GetPerson().GetId(), ss.GetCredentialId(), ss.GetId(), err)
		return
	}
	var target string
	if person == "" {
		snap := s.log.Snapshot()
		if b, derr := hex.DecodeString(req.GetKey().GetCredentialId()); derr == nil && len(b) > 0 {
			if _, ok := snap.Credential(b); ok {
				target = hex.EncodeToString(b)
			}
		} else if b, derr := base64.RawURLEncoding.Strict().DecodeString(req.GetPasskey().GetCredentialId()); derr == nil && len(b) > 0 {
			if _, ok := snap.Passkey(b); ok {
				target = hex.EncodeToString(b)
			}
		}
	}
	s.note(action, person, hex.EncodeToString(key), target, err)
}
