package query

import (
	"os"
	"path/filepath"
	"unsafe"
)

// The answers about a repository's head that its pages open with (src/source, keptRead and the
// Arrow stats), one kept file per answer and repository (keptfile.go): the key that names the
// whole question, then the answer's bytes. They follow the snapshot alone, so a file is good
// until the next one, or until Repair rewrites names (dropAnswers).

// AnswersVersion is the format of the kept answers. Raise it when what one of them says changes
// for a snapshot that stays: an answer kept by an older ahto is then read again. TestKeptAnswersVersion
// (src/source) fails when it was forgotten.
const AnswersVersion = 1

// answerKinds are the kept answers by the name of their call.
var answerKinds = map[string]keptKind{
	"ListHistory":    answerKind("history"),
	"ListAuthors":    answerKind("authors"),
	"GetActivity":    answerKind("months"),
	"GetFileSummary": answerKind("summary"),
	"GetTree":        answerKind("tree"),
	"stats":          answerKind("stats"),
}

func answerKind(prefix string) keptKind {
	return keptKind{prefix: prefix, magic: [4]byte{'A', 'H', 'A', 'N'}, version: AnswersVersion}
}

// KeepAnswer keeps b as the answer of the call name to the question key at r's snapshot; false
// when the call is not one of answerKinds or the file cannot be written.
func (r *Repo) KeepAnswer(name, key string, b []byte) bool {
	k, ok := answerKinds[name]
	return ok && r.e.writeKept(k, r, func(w *keptWriter) {
		w.str(name)
		w.str(key)
		w.buf.Write(b)
	})
}

// KeptAnswer is what KeepAnswer kept for the same call, question and snapshot: the bytes as they
// were read, without a copy.
func (r *Repo) KeptAnswer(name, key string) ([]byte, bool) {
	k, ok := answerKinds[name]
	if !ok {
		return nil, false
	}
	d := r.e.readKept(k, r)
	if d == nil || d.str() != name || d.str() != key || d.err != nil {
		return nil, false
	}
	return unsafe.Slice(unsafe.StringData(d.s), len(d.s)), true //nolint:gosec // d.s is a buffer of this call alone
}

// dropAnswers deletes the kept answers of every repository.
func (e *Engine) dropAnswers() {
	if e.dir == "" {
		return
	}
	for _, k := range answerKinds {
		files, _ := filepath.Glob(filepath.Join(e.dir, "warm", k.prefix+"-*.bin"))
		for _, f := range files {
			if st, err := os.Lstat(f); err == nil && st.Mode().IsRegular() {
				_ = os.Remove(f)
			}
		}
	}
}
