// Package secscan finds signals of risk in a repository's files without running them:
// secrets written into the code, calls that are often a flaw, and files that should not be
// in a repository at all (atlas/rfc/0009, step D). The rules are a curated list in Go,
// each with its source. A secret's value never leaves the package: a hit carries the rule,
// the line and a fingerprint (a hash), never the text matched.
package secscan

import (
	"bytes"
	"fmt"
	"math"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/inorbithr/ahto/src/filerole"
	"github.com/inorbithr/ahto/src/internal/digest"
)

// The kinds of hit.
const (
	KindSecret    = "secret"
	KindDangerous = "dangerous_call"
	KindSensitive = "sensitive_file"
)

// MaxHitsPerFile bounds the hits of one file, so a generated or minified file cannot fill
// a scan.
const MaxHitsPerFile = 50

// Hit is one signal in one file.
type Hit struct {
	Kind     string
	RuleID   string
	Title    string
	CWE      string // such as CWE-798
	Severity string // critical, high, medium or low
	// Line is 1-based; 0 for a hit on the whole file (a sensitive file).
	Line int
	// Fingerprint identifies a secret without holding it: "sha256:" and 16 hex digits.
	// Empty for the other kinds.
	Fingerprint string
	// Audit marks code a reviewer reads, not a flaw: an unsafe block, a transmute, Go's
	// unsafe package. It is counted, not listed, and does not count toward MaxHitsPerFile.
	Audit bool
	// Documented says the code's safety is written down (a SAFETY comment on the line, above
	// it, or on its unsafe block or function). Rust audit hits only.
	Documented bool
	// Suppressed says the line carries a reasoned linter comment, "//nolint:gosec // why" for
	// a Go rule: the author's claim, which the caller sets aside (listed on request, not
	// counted) and does not hide. Reason is the comment's text.
	Suppressed bool
	// Reviewed says the line, or the comment line above it, carries "ahto-scan: reviewed
	// <reason>", in any language: a note added after a per-call triage. Set aside the same
	// way; Reason is the note's text. Reviewed wins when both marks are on a line.
	Reviewed bool
	// Reason is the text after the mark of a Suppressed or Reviewed hit; empty otherwise.
	Reason string
	// InTest says the line is test code by the language's own marks (Rust's #[cfg(test)]
	// and #[test]); a file that is a test by its path is the caller's to judge.
	InTest bool
}

// secretRule finds one kind of secret. The regular expressions, keywords and entropy
// floors of the rules marked gitleaks are those of gitleaks' default configuration
// (https://github.com/gitleaks/gitleaks, config/gitleaks.toml, MIT licence, read
// 2026-11-25), rewritten for Go's RE2 where needed.
type secretRule struct {
	id, title, cwe, severity string
	keywords                 []string       // lower case; the content must hold one
	re                       *regexp.Regexp // group 1 is the secret, else the whole match
	entropy                  float64        // the least Shannon entropy of the secret in bits per byte
	// byName hashes the rule, the path and the name assigned to (group 2) in place of the
	// value: a password a person chose can be short enough to guess from its hash.
	byName bool
	files  func(p string) bool // only files this holds for; nil for all
	// pair is the second half a hit needs near it (group 1 of the expression); the
	// fingerprint covers both, and the generic rule counts neither again.
	pair *regexp.Regexp
	// prefix is how a secret of the rule starts, case and all. Candidates lists a prefix
	// that re did not match, such as the "sk-ant-…" of a form's placeholder, so a check of
	// published pages shows it with the reason it is not a secret. Nil for the generic rule.
	prefix *regexp.Regexp
}

// awsSecretKey is an AWS secret access key: exactly 40 base64 characters.
var awsSecretKey = regexp.MustCompile(`(?:^|[^A-Za-z0-9/+])([A-Za-z0-9/+]{40})(?:[^A-Za-z0-9/+=]|$)`)

// awsPairLines is how many lines before and after a key id its secret key may be.
const awsPairLines = 5

// pairValue says whether v can be the secret half of a pair: random, with both cases, and
// not a stand-in.
func pairValue(v string) bool {
	return strings.ContainsAny(v, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") && strings.ContainsAny(v, "abcdefghijklmnopqrstuvwxyz") &&
		Entropy(v) > 4 && !placeholder(v)
}

// mixed says whether a value assigned to a secret's name looks made, not named: two of
// lower case, upper case and digits, or a symbol. "access_token_name" is a name.
func mixed(v string) bool {
	var lower, upper, digit bool
	for _, c := range v {
		switch {
		case 'a' <= c && c <= 'z':
			lower = true
		case 'A' <= c && c <= 'Z':
			upper = true
		case '0' <= c && c <= '9':
			digit = true
		case c != '_' && c != '-' && c != '.':
			return true
		}
	}
	return lower && upper || lower && digit || upper && digit
}

const (
	cweHardCoded    = "CWE-798" // Use of Hard-coded Credentials
	cweHardCodedKey = "CWE-321" // Use of Hard-coded Cryptographic Key
)

var secretRules = []secretRule{
	// gitleaks aws-access-token, paired: a key id alone signs nothing and is in docs, test
	// fixtures and SDK samples by the thousand, so a hit needs its secret access key (40
	// base64 characters) within awsPairLines lines of it.
	{id: "aws-access-key", title: "AWS access key with its secret key", cwe: cweHardCoded, severity: "critical",
		keywords: []string{"a3t", "akia", "asia", "abia", "acca"}, entropy: 3, pair: awsSecretKey, prefix: regexp.MustCompile(`\bAKIA`),
		re: regexp.MustCompile(`\b((?:A3T[A-Z0-9]|AKIA|ASIA|ABIA|ACCA)[A-Z2-7]{16})\b`)},
	// gitleaks github-pat, github-oauth, github-app-token and github-fine-grained-pat.
	{id: "github-pat", title: "GitHub personal access token", cwe: cweHardCoded, severity: "critical",
		keywords: []string{"ghp_"}, entropy: 3, prefix: regexp.MustCompile(`\bghp_`), re: regexp.MustCompile(`ghp_[0-9a-zA-Z]{36}`)},
	{id: "github-oauth", title: "GitHub OAuth access token", cwe: cweHardCoded, severity: "critical",
		keywords: []string{"gho_"}, entropy: 3, prefix: regexp.MustCompile(`\bgho_`), re: regexp.MustCompile(`gho_[0-9a-zA-Z]{36}`)},
	{id: "github-app-token", title: "GitHub App token", cwe: cweHardCoded, severity: "critical",
		keywords: []string{"ghu_", "ghs_"}, entropy: 3, prefix: regexp.MustCompile(`\bgh[us]_`), re: regexp.MustCompile(`(?:ghu|ghs)_[0-9a-zA-Z]{36}`)},
	{id: "github-fine-grained-pat", title: "GitHub fine-grained personal access token", cwe: cweHardCoded, severity: "critical",
		keywords: []string{"github_pat_"}, entropy: 3, prefix: regexp.MustCompile(`\bgithub_pat_`), re: regexp.MustCompile(`github_pat_\w{82}`)},
	// gitleaks private-key: the header, at least 64 bytes of body, and the footer, so a
	// header quoted in code or docs is not a key.
	{id: "private-key", title: "Private key", cwe: cweHardCodedKey, severity: "critical",
		keywords: []string{"-----begin"}, prefix: regexp.MustCompile(`-----BEGIN[ A-Z0-9_-]{0,100}PRIVATE KEY`),
		re: regexp.MustCompile(`(?i)-----BEGIN[ A-Z0-9_-]{0,100}PRIVATE KEY(?: BLOCK)?-----[\s\S-]{64,}?KEY(?: BLOCK)?-----`)},
	// gitleaks slack-bot-token, slack-user-token, slack-app-token and slack-webhook-url.
	{id: "slack-bot-token", title: "Slack bot token", cwe: cweHardCoded, severity: "high",
		keywords: []string{"xoxb"}, entropy: 3, prefix: regexp.MustCompile(`\bxoxb-`), re: regexp.MustCompile(`xoxb-[0-9]{10,13}-[0-9]{10,13}[a-zA-Z0-9-]*`)},
	{id: "slack-user-token", title: "Slack user token", cwe: cweHardCoded, severity: "high",
		keywords: []string{"xoxp-", "xoxe-"}, entropy: 2, prefix: regexp.MustCompile(`\bxox[pe]-`), re: regexp.MustCompile(`xox[pe](?:-[0-9]{10,13}){3}-[a-zA-Z0-9-]{28,34}`)},
	{id: "slack-app-token", title: "Slack app-level token", cwe: cweHardCoded, severity: "high",
		keywords: []string{"xapp"}, entropy: 2, prefix: regexp.MustCompile(`\bxapp-`), re: regexp.MustCompile(`(?i)xapp-\d-[A-Z0-9]+-\d+-[a-z0-9]+`)},
	{id: "slack-webhook-url", title: "Slack incoming webhook URL", cwe: cweHardCoded, severity: "medium",
		keywords: []string{"hooks.slack.com"},
		re:       regexp.MustCompile(`(?:https?://)?hooks\.slack\.com/(?:services|workflows|triggers)/[A-Za-z0-9+/]{43,56}`)},
	// gitleaks anthropic-api-key and anthropic-admin-api-key, widened to the OAuth access
	// and refresh tokens of a Claude subscription (sk-ant-oat01-, sk-ant-ort01-): an agent
	// run holds one of them in its environment.
	{id: "anthropic-key", title: "Anthropic API key or OAuth token", cwe: cweHardCoded, severity: "critical",
		keywords: []string{"sk-ant-"}, entropy: 3, prefix: regexp.MustCompile(`\bsk-ant-`), re: regexp.MustCompile(`\bsk-ant-(?:api|admin|oat|ort)\d{2}-[\w-]{80,120}`)},
	// gitleaks gcp-api-key: Google API keys (Maps, Firebase, Cloud).
	{id: "google-api-key", title: "Google API key", cwe: cweHardCoded, severity: "high",
		keywords: []string{"aiza"}, entropy: 4, prefix: regexp.MustCompile(`\bAIza`), re: regexp.MustCompile("\\b(AIza[\\w-]{35})(?:[`'\"\\s;]|\\\\[nr]|$)")},
	// After gitleaks generic-api-key (entropy 3.5), narrower: a quoted value assigned to a
	// name that says password, secret, token or API key.
	{id: "generic-secret", title: "Secret assigned in code", cwe: cweHardCoded, severity: "medium",
		keywords: []string{"passw", "passwd", "pwd", "secret", "token", "key"}, entropy: 3.5, byName: true,
		re: regexp.MustCompile("(?i)([\\w.-]{0,40}(?:passw(?:or)?d|pwd|secret|token|api[_-]?key|access[_-]?key|auth[_-]?key|private[_-]?key))" +
			"[\"']?[ \\t]*(?::=|=>|==?|:)[ \\t]*[`'\"]([^\\s`'\"]{8,200})[`'\"]")},
	// The same with the value bare, in config and env files only.
	{id: "generic-secret", title: "Secret assigned in a config file", cwe: cweHardCoded, severity: "medium",
		keywords: []string{"passw", "passwd", "pwd", "secret", "token", "key"}, entropy: 3.5, byName: true, files: configFile,
		re: regexp.MustCompile("(?im)^[ \\t]*(?:export[ \\t]+)?([\\w.-]{0,40}(?:passw(?:or)?d|pwd|secret|token|api[_-]?key|access[_-]?key|auth[_-]?key|private[_-]?key)[\\w.-]{0,20})" +
			"[ \\t]*[=:][ \\t]*([^\\s`'\"#]{8,200})[ \\t]*$")},
}

// notSecretName says whether a name the generic rule matched says by its last word that it
// holds something next to a secret, not the secret: AWS_ACCESS_KEY_ID, tokenName,
// secret-path, API_KEY_HEADER. A key id goes out with every use of its key; the
// aws-access-key rule reports one only with its secret beside it.
func notSecretName(name string) bool {
	last := name
	if i := strings.LastIndexAny(name, "_.-"); i >= 0 {
		last = name[i+1:]
	} else {
		for i := len(name) - 1; i > 0; i-- { // camelCase: the last capital after a small letter starts the word
			if name[i] >= 'A' && name[i] <= 'Z' && name[i-1] >= 'a' && name[i-1] <= 'z' {
				last = name[i:]
				break
			}
		}
	}
	if last == name {
		return false
	}
	switch strings.ToLower(last) {
	case "id", "ids", "name", "names", "path", "file", "header", "type", "len", "length", "field", "url", "uri", "env", "var", "prefix":
		return true
	}
	return false
}

// configFile says whether p is a config or env file, where values are written bare.
func configFile(p string) bool {
	base := strings.ToLower(path.Base(p))
	switch path.Ext(base) {
	case ".env", ".ini", ".cfg", ".conf", ".properties", ".yaml", ".yml", ".toml":
		return true
	}
	return strings.HasPrefix(base, ".env")
}

// placeholder says whether a matched value is a stand-in, not a secret: AWS' documented
// example keys end in EXAMPLE (gitleaks allows them too), and templates and docs fill
// values with x, *, an ellipsis, <name>, ${VAR} or {{ var }}, or say they are fake.
func placeholder(v string) bool { return placeholderMark(v) != "" }

// placeholderMark is the part of v that makes it a stand-in, such as "example" or "…",
// or "" when nothing does.
func placeholderMark(v string) string {
	l := strings.ToLower(v)
	for _, s := range []string{"example", "xxxx", "****", "…", "...", "<", "${", "{{", "%s", "your", "changeme", "placeholder", "dummy", "redacted",
		"fake", "sample", "mock", "notreal"} {
		if strings.Contains(l, s) {
			return s
		}
	}
	for _, s := range []string{"http", "/", "$"} {
		if strings.HasPrefix(l, s) {
			return s
		}
	}
	return ""
}

// Entropy is the Shannon entropy of s in bits per byte.
func Entropy(s string) float64 {
	if s == "" {
		return 0
	}
	var n [256]int
	for i := range len(s) {
		n[s[i]]++
	}
	h, l := 0.0, float64(len(s))
	for _, c := range n {
		if c > 0 {
			p := float64(c) / l
			h -= p * math.Log2(p)
		}
	}
	return h
}

// fingerprint hashes the parts, never returned, into a short stable id.
func fingerprint(parts ...string) string {
	b := make([][]byte, 0, 2*len(parts))
	for _, p := range parts {
		b = append(b, []byte(p), []byte{0})
	}
	return digest.Tagged(8, b...)
}

// callRule finds one kind of dangerous call on a line of code. The CWEs follow gosec
// (https://github.com/securego/gosec), bandit (https://bandit.readthedocs.io),
// flawfinder (https://dwheeler.com/flawfinder/) and eslint-plugin-security and
// eslint-plugin-react's no-danger (read 2026-11-25).
type callRule struct {
	id, title, cwe, severity string
	exts                     []string // the file extensions it reads
	keyword                  string   // a literal the line must hold, for speed
	re                       *regexp.Regexp
	file                     *regexp.Regexp // the file must also match this
	// raw rules match the line as written, at a string's opening quote: an import path.
	raw bool
	// audit hits are code a reviewer reads, not flaws: counted, not listed (Hit.Audit).
	audit bool
	// check reads the call's arguments (re ends at its opening parenthesis), or with
	// assign the right side of the assignment as argument 0; false drops the hit.
	check  func(call) bool
	assign bool
	// literal rules match a field of a composite literal: check gets the literal's type
	// (websocket.AcceptOptions, &tls.Config) as the call's name (literalType).
	literal bool
}

var (
	goExt     = []string{".go"}
	cExt      = []string{".c", ".h", ".cc", ".cpp", ".cxx", ".hpp", ".hh", ".hxx"}
	rustExt   = filerole.RustExts
	pythonExt = []string{".py", ".pyw"}
	jsExt     = filerole.JSExts
)

// importSpec matches the import of path on a line of its own, bare, aliased or after
// "import": group 1 is the quoted path. A string of that text anywhere else (a rule table,
// a message) is not an import.
func importSpec(path string) *regexp.Regexp {
	return regexp.MustCompile(`^[ \t]*(?:import[ \t]+)?(?:[\w.]+[ \t]+)?("` + regexp.QuoteMeta(path) + `")[ \t]*(?://[^\n]*)?\s*$`)
}

// mathRandSecret is a call of a package called rand with a secret-like name on the same
// line, before it (token := rand.Int()) or after it (rand.Read(sessionID)).
var mathRandSecret = func() *regexp.Regexp {
	const word = `\w*(?:token|secret|password|passwd|nonce|salt|session|apikey|api_key)\w*`
	const call = `\brand\.[A-Za-z]\w*\(`
	return regexp.MustCompile(`(?i)\b` + word + `\b[^\n]*` + call + `|` + call + `[^\n]*\b` + word + `\b`)
}()

// reasonedNolint is a golangci-lint directive that names gosec and says why after it:
// "//nolint:gosec // a seeded pick, not a secret". A bare "//nolint:gosec" gives no reason
// and does not count. The comment is the repository author's claim, so a hit it covers is
// set aside, still listed, with the line to read.
var reasonedNolint = regexp.MustCompile(`//[ \t]*nolint:[\w,-]*\bgosec\b[\w,-]*[ \t]*(?://|--)[ \t]*(\S.*)`)

// reviewedNote is ahto's own mark for a finding a person read and judged, in any language:
// "ahto-scan: reviewed <reason>", where the reason names the evidence, such as
// "ahto-scan: reviewed own renderer, allowlists (atlas/studies/0062-...)". Without a reason
// it does not count.
var reviewedNote = regexp.MustCompile(`ahto-scan:[ \t]*reviewed[ \t]+(\S.*)`)

// reviewed gives the reason of the reviewedNote line k (0-based) carries in a comment, or
// the line above carries as a comment of its own; ok is false when neither does. Only comment text counts: the same words in a
// string do not. code is data with its comments blanked (mask), so a comment is where the
// two differ (from the first changed byte of the line to the last).
func reviewed(data, code []byte, starts []int, k int) (reason string, ok bool) {
	comment := func(k int) (text []byte, only bool) {
		from, to := starts[k], len(data)
		if k+1 < len(starts) {
			to = starts[k+1]
		}
		first, last := -1, -1 // the comment's span: the bytes mask changed, and the spaces between
		for i := from; i < to; i++ {
			if data[i] != code[i] {
				if first < 0 {
					first = i
				}
				last = i
			}
		}
		if first >= 0 {
			text = data[first : last+1]
		}
		return text, len(bytes.Trim(code[from:to], "{} \t\r\n")) == 0 && // {/* */} is a JSX comment
			len(bytes.TrimSpace(text)) > 0
	}
	if text, _ := comment(k); reviewedNote.Match(text) {
		return noteReason(reviewedNote, text), true
	}
	if k == 0 {
		return "", false
	}
	text, only := comment(k - 1)
	if only && reviewedNote.Match(text) {
		return noteReason(reviewedNote, text), true
	}
	return "", false
}

// noteReason is the first group of re in text, without the closing of a block comment.
func noteReason(re *regexp.Regexp, text []byte) string {
	m := re.FindSubmatch(text)
	b := bytes.TrimSpace(m[1])
	b = bytes.TrimSpace(bytes.TrimSuffix(b, []byte("*/")))
	b = bytes.TrimSpace(bytes.TrimSuffix(b, []byte("-->")))
	r := string(b) // a copy, so the line can go
	if rs := []rune(r); len(rs) > maxReasonRunes {
		r = strings.TrimSpace(string(rs[:maxReasonRunes])) + "…"
	}
	return r
}

// maxReasonRunes caps a set-aside reason, which feeds Finding.aside_reason: a comment can be long.
const maxReasonRunes = 200

var callRules = []callRule{
	// Go, after gosec.
	{id: "go-unsafe", title: "unsafe package: memory safety is off (gosec G103)", cwe: "CWE-242", severity: "low", exts: goExt, audit: true,
		keyword: "unsafe.", re: regexp.MustCompile(`\bunsafe\.(?:Pointer|Slice|SliceData|String|StringData|Add)\b`)},
	{id: "go-exec-variable", title: "exec.Command with a non-constant argument: command injection (gosec G204)", cwe: "CWE-78", severity: "medium",
		exts: goExt, keyword: "exec.Command", re: regexp.MustCompile(`\bexec\.Command(Context)?\(`), check: anyVariable},
	{id: "go-weak-hash-md5", title: "crypto/md5 is a broken hash (gosec G401, G501)", cwe: "CWE-328", severity: "low", exts: goExt, raw: true,
		keyword: "crypto/md5", re: importSpec("crypto/md5")},
	{id: "go-weak-hash-sha1", title: "crypto/sha1 is a broken hash (gosec G401, G505)", cwe: "CWE-328", severity: "low", exts: goExt, raw: true,
		keyword: "crypto/sha1", re: importSpec("crypto/sha1")},
	// Only a tls.Config, as gosec: other types have a field of the same name for another
	// check (websocket.AcceptOptions' turns off its Origin check, not TLS).
	{id: "go-tls-insecure-skip-verify", title: "TLS certificate checks turned off (gosec G402)", cwe: "CWE-295", severity: "high", exts: goExt,
		keyword: "InsecureSkipVerify", re: regexp.MustCompile(`\bInsecureSkipVerify\s*:\s*true\b`), literal: true, check: tlsConfig},
	// A call of math/rand whose line names a token, secret, password, nonce, salt or session:
	// the import alone makes nothing (a jitter, a shuffle or a seeded pick is not a secret).
	{id: "go-math-rand-secret", title: "math/rand call that makes a token or secret: predictable (gosec G404)", cwe: "CWE-338", severity: "medium",
		exts: goExt, keyword: "rand.", re: mathRandSecret, file: regexp.MustCompile(`"math/rand(?:/v2)?"`)},
	// C and C++, after flawfinder, which also rates a constant argument lower: a constant
	// source of strcpy has a known length, a constant format of sprintf with no %s a known
	// longest output, a constant command of system no injection.
	{id: "c-strcpy", title: "strcpy of a variable: no bound on the copy", cwe: "CWE-120", severity: "medium", exts: cExt, keyword: "strcpy",
		re: regexp.MustCompile(`\bstrcpy\s*\(`), check: variableArg(1)},
	{id: "c-strcat", title: "strcat of a variable: no bound on the copy", cwe: "CWE-120", severity: "medium", exts: cExt, keyword: "strcat",
		re: regexp.MustCompile(`\bstrcat\s*\(`), check: variableArg(1)},
	{id: "c-sprintf", title: "sprintf with a variable format or %s: no bound on the output", cwe: "CWE-120", severity: "medium", exts: cExt,
		keyword: "sprintf", re: regexp.MustCompile(`\bv?sprintf\s*\(`), check: sprintfUnbounded},
	{id: "c-gets", title: "gets: always unbounded, removed from C11", cwe: "CWE-242", severity: "high", exts: cExt, keyword: "gets",
		re: regexp.MustCompile(`(?:^|[^\w.>])gets\s*\(`)},
	{id: "c-system", title: "system with a variable command: runs a shell", cwe: "CWE-78", severity: "medium", exts: cExt, keyword: "system",
		re: regexp.MustCompile(`(?:^|[^\w.>:])system\s*\(`), check: variableArg(0)},
	{id: "c-popen", title: "popen with a variable command: runs a shell", cwe: "CWE-78", severity: "medium", exts: cExt, keyword: "popen",
		re: regexp.MustCompile(`(?:^|[^\w.>:])popen\s*\(`), check: variableArg(0)},
	// Rust: an unsafe block or a transmute is how Rust says "a person checked this", and
	// the Rust project asks for a SAFETY comment on each. They are counted, with how many
	// are documented and how many are tests, not listed as flaws.
	{id: "rust-unsafe-block", title: "unsafe block", cwe: "CWE-242", severity: "low", exts: rustExt, keyword: "unsafe", audit: true,
		re: regexp.MustCompile(`\bunsafe\s*\{`)},
	{id: "rust-transmute", title: "mem::transmute: reinterprets bits as another type", cwe: "CWE-843", severity: "medium", exts: rustExt,
		keyword: "transmute", audit: true, re: regexp.MustCompile(`\btransmute(?:_copy)?\s*(?:::\s*<.*?>)?\s*\(`)},
	// Python, after bandit; a constant argument is not code from outside.
	{id: "py-eval", title: "eval of a variable runs it as code (bandit B307)", cwe: "CWE-95", severity: "high", exts: pythonExt, keyword: "eval",
		re: regexp.MustCompile(`(?:^|[^\w.])eval\s*\(`), check: variableArg(0)},
	{id: "py-exec", title: "exec of a variable runs it as code (bandit B102)", cwe: "CWE-95", severity: "high", exts: pythonExt, keyword: "exec",
		re: regexp.MustCompile(`(?:^|[^\w.])exec\s*\(`), check: variableArg(0)},
	{id: "py-pickle-load", title: "pickle loads run code from the data (bandit B301)", cwe: "CWE-502", severity: "high", exts: pythonExt,
		keyword: "pickle", re: regexp.MustCompile(`\b(?:c?[pP]ickle|_pickle|dill)\.loads?\s*\(`)},
	{id: "py-subprocess-shell", title: "subprocess with shell=True and a variable command: command injection (bandit B602)", cwe: "CWE-78",
		severity: "high", exts: pythonExt, keyword: "subprocess", re: regexp.MustCompile(`\bsubprocess\.\w+\s*\(`), check: subprocessShell},
	{id: "py-yaml-load", title: "yaml.load without a safe Loader builds any object (bandit B506)", cwe: "CWE-502", severity: "medium",
		exts: pythonExt, keyword: "yaml.load", re: regexp.MustCompile(`\byaml\.load\s*\(`), check: yamlUnsafeLoader},
	// JavaScript and TypeScript, after eslint-plugin-security and react/no-danger.
	{id: "js-eval", title: "eval of a variable runs it as code", cwe: "CWE-95", severity: "high", exts: jsExt, keyword: "eval",
		re: regexp.MustCompile(`(?:^|[^\w.$])eval\s*\(`), check: variableArg(0)},
	{id: "js-new-function", title: "new Function from a variable runs it as code", cwe: "CWE-95", severity: "medium", exts: jsExt,
		keyword: "Function", re: regexp.MustCompile(`\bnew\s+Function\s*\(`), check: anyVariable},
	{id: "js-child-process-exec", title: "child_process exec of a variable runs a shell: command injection", cwe: "CWE-78", severity: "high",
		exts: jsExt, keyword: "exec", re: regexp.MustCompile(`(?:child_process\.|\bcp\.|(?:^|[^\w.$]))exec(?:Sync)?\s*\(`),
		file: regexp.MustCompile(`child_process`), check: variableArg(0)},
	{id: "js-inner-html", title: "innerHTML set from a variable: cross-site scripting", cwe: "CWE-79", severity: "medium", exts: jsExt,
		keyword: "HTML", re: regexp.MustCompile(`\.(?:inner|outer)HTML\s*\+?=[^=]`), assign: true, check: variableArg(0)},
	{id: "js-dangerously-set-inner-html", title: "dangerouslySetInnerHTML: cross-site scripting", cwe: "CWE-79", severity: "medium",
		exts: jsExt, keyword: "dangerouslySetInnerHTML", re: regexp.MustCompile(`\bdangerouslySetInnerHTML\b`)},
}

// sensitiveRule is a file that should not be in a repository: keys, credentials and state
// that holds them. After gitleaks' and GitHub's lists of sensitive file names and the
// OWASP guidance on secrets in source (read 2026-11-25).
type sensitiveRule struct {
	id, title, severity string
	match               func(p, base, ext string) bool
}

const cweSensitiveFile = "CWE-540" // Inclusion of Sensitive Information in Source Code

var sensitiveRules = []sensitiveRule{
	{"env-file", "Environment file with settings and secrets", "high", func(_, base, _ string) bool {
		if base != ".env" && !strings.HasPrefix(base, ".env.") {
			return false
		}
		for _, s := range []string{"example", "sample", "template", "dist", "defaults", "schema"} {
			if strings.Contains(base, s) {
				return false
			}
		}
		return true
	}},
	{"ssh-private-key", "SSH private key", "critical", func(_, base, _ string) bool {
		switch base {
		case "id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "id_ecdsa_sk", "id_ed25519_sk":
			return true
		}
		return false
	}},
	{"pem-file", "PEM file: a key or certificate", "medium", func(_, _, ext string) bool { return ext == ".pem" }},
	{"pkcs12-file", "PKCS #12 key store", "high", func(_, _, ext string) bool { return ext == ".p12" || ext == ".pfx" }},
	{"java-keystore", "Java key store", "high", func(_, _, ext string) bool { return ext == ".keystore" || ext == ".jks" }},
	{"pypirc", "PyPI upload credentials", "high", func(_, base, _ string) bool { return base == ".pypirc" }},
	{"credentials-json", "Service account or OAuth credentials", "high", func(_, base, _ string) bool {
		return base == "credentials.json" || base == "client_secret.json" || strings.HasPrefix(base, "client_secret_") && strings.HasSuffix(base, ".json")
	}},
	{"terraform-state", "Terraform state: holds secrets in plain text", "high", func(_, base, _ string) bool {
		return strings.HasSuffix(base, ".tfstate") || strings.HasSuffix(base, ".tfstate.backup")
	}},
	{"htpasswd", "Apache password file", "high", func(_, base, _ string) bool { return base == ".htpasswd" }},
	{"wp-config", "WordPress config with the database password", "medium", func(_, base, _ string) bool { return base == "wp-config.php" }},
	{"kubeconfig", "Kubernetes credentials", "high", func(p, base, _ string) bool {
		return base == "kubeconfig" || strings.HasSuffix(p, ".kube/config")
	}},
}

// Path is the sensitive-file hit of the file at p (slash separated, from the repository
// root), decided by its name alone, so a binary key store needs no reading.
func Path(p string) (Hit, bool) {
	l := strings.ToLower(p)
	base := path.Base(l)
	ext := path.Ext(base)
	for _, r := range sensitiveRules {
		if r.match(l, base, ext) {
			return Hit{Kind: KindSensitive, RuleID: r.id, Title: r.title, CWE: cweSensitiveFile, Severity: r.severity}, true
		}
	}
	return Hit{}, false
}

// PublicCertOnly says whether data is a PEM file of public certificates only: it holds a
// CERTIFICATE block and no PRIVATE KEY block of any kind (RSA, EC, OpenSSH, encrypted). A
// by-name key-file hit (pem-file) does not apply to it: a certificate is public by design.
func PublicCertOnly(data []byte) bool {
	return (bytes.Contains(data, []byte("-----BEGIN CERTIFICATE-----")) || bytes.Contains(data, []byte("-----BEGIN TRUSTED CERTIFICATE-----"))) &&
		!bytes.Contains(data, []byte("PRIVATE KEY"))
}

// found is one secret the secret rules matched: the rule, the whole match, the secret's
// span in it, the name it is assigned to (a byName rule) and the span of the second half
// of a pair (a pair rule).
type found struct {
	rule         *secretRule
	match, value [2]int
	second       [2]int
	name         string
}

// secrets calls f for each secret of data, rule by rule, until f returns false. Scan
// reports them and Redact masks them, so both see the same secrets. lower is data in lower
// case and index builds the line index once. skip, when not nil, gets each match that is
// not a secret with the reason (Candidates).
func secrets(p string, data, lower []byte, index func() *lineIndex, f func(found) bool, skip func(found, string)) {
	var spans [][2]int // the secrets of the specific rules, which the generic rule does not count again
	for i := range secretRules {
		r := &secretRules[i]
		if (r.files != nil && !r.files(p)) || !containsAny(lower, r.keywords) {
			continue
		}
		for _, m := range r.re.FindAllSubmatchIndex(data, -1) {
			hit := found{rule: r, match: [2]int{m[0], m[1]}, value: [2]int{m[0], m[1]}}
			if len(m) >= 4 && m[2] >= 0 {
				hit.value = [2]int{m[2], m[3]}
			}
			if r.byName && len(m) >= 6 && m[4] >= 0 {
				hit.name, hit.value = string(data[hit.value[0]:hit.value[1]]), [2]int{m[4], m[5]}
			}
			var quote byte // what stands before the value: the quote the rule matched
			if hit.value[0] > 0 {
				quote = data[hit.value[0]-1]
			}
			if why := dismissal(r, p, string(data[hit.value[0]:hit.value[1]]), hit.name, quote); why != "" {
				if skip != nil {
					skip(hit, why)
				}
				continue
			}
			if r.byName && overlaps(spans, m[4], m[5]) {
				continue
			}
			if r.pair != nil {
				lines := index()
				second, ok := pairNear(r.pair, data, lines.line(m[0]), lines)
				if !ok {
					if skip != nil {
						skip(hit, fmt.Sprintf("no secret key within %d lines", awsPairLines))
					}
					continue
				}
				spans = append(spans, second)
				hit.second = second
			}
			if !r.byName {
				spans = append(spans, [2]int{m[0], m[1]})
			}
			if !f(hit) {
				return
			}
		}
	}
}

// fingerprint is the secret's Hit.Fingerprint: of its value, of both halves of a pair, or
// of the name and file of a value a person may have chosen.
func (f found) fingerprint(p string, data []byte) string {
	switch {
	case f.rule.byName:
		return fingerprint(f.rule.id, p, strings.ToLower(f.name))
	case f.rule.pair != nil:
		return fingerprint(f.rule.id, string(data[f.value[0]:f.value[1]]), string(data[f.second[0]:f.second[1]]))
	}
	return fingerprint(f.rule.id, string(data[f.value[0]:f.value[1]]))
}

// codeIdentifier is a dotted code name such as protocol.Settings.WriteToken.
var codeIdentifier = regexp.MustCompile(`^[A-Za-z_]+(?:\.[A-Za-z_]+)+$`)

// markdown says whether p is a Markdown file, where prose names code in backticks.
func markdown(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".md", ".mdx", ".markdown":
		return true
	}
	return false
}

// dismissal says why the value v a rule r matched in the file at p (assigned to name, for
// the generic rule, after the quote character quote) is not a secret, or "" when it is one.
func dismissal(r *secretRule, p, v, name string, quote byte) string {
	switch {
	case r.byName && quote == '`' && markdown(p) && codeIdentifier.MatchString(v):
		return "a code identifier in backticks in prose" // as in a sentence about a setting
	case placeholderMark(v) != "":
		return fmt.Sprintf("placeholder %q", placeholderMark(v))
	case r.entropy > 0 && repeated(v):
		return "repeated characters"
	case r.entropy > 0 && Entropy(v) < r.entropy:
		return fmt.Sprintf("low entropy, %.1f bits per byte below %.1f", Entropy(v), r.entropy)
	case r.byName && !mixed(v):
		return "a word, not a made value"
	case r.byName && notSecretName(name):
		return "its name says it is not the secret"
	}
	return ""
}

// repeated says whether v is one or two characters over and over, such as "0000" or "abab".
func repeated(v string) bool {
	var seen [256]bool
	n := 0
	for i := range len(v) {
		if !seen[v[i]] {
			seen[v[i]] = true
			n++
		}
	}
	return len(v) >= 4 && n <= 2
}

// Mask is what Redact writes in place of a secret.
const Mask = "[secret]"

// Redact returns text with every secret the secret rules find masked, read as a config
// file so a bare NAME=value line counts too. It is for text that is kept or shown, such as
// a model's prompt or a tool's output, where Scan's hits would only say a secret is there.
func Redact(text string) string {
	data := []byte(text)
	lower := bytes.ToLower(data)
	var lines *lineIndex
	index := func() *lineIndex {
		if lines == nil {
			lines = newLineIndex(data)
		}
		return lines
	}
	var cut [][2]int
	secrets(".env", data, lower, index, func(f found) bool {
		cut = append(cut, f.value)
		if f.rule.pair != nil {
			cut = append(cut, f.second)
		}
		return true
	}, nil)
	if len(cut) == 0 {
		return text
	}
	slices.SortFunc(cut, func(a, b [2]int) int { return a[0] - b[0] })
	var b strings.Builder
	at := 0
	for _, c := range cut {
		if c[1] <= at {
			continue
		}
		b.WriteString(text[at:max(at, c[0])])
		b.WriteString(Mask)
		at = c[1]
	}
	b.WriteString(text[at:])
	return b.String()
}

// HasSecret reports whether Redact would mask something in data. It stops at the first
// find and copies nothing but the lower-case view the rules read, so it fits a check that
// refuses the data rather than rewrites it.
func HasSecret(data []byte) bool {
	lower := bytes.ToLower(data)
	var lines *lineIndex
	index := func() *lineIndex {
		if lines == nil {
			lines = newLineIndex(data)
		}
		return lines
	}
	hit := false
	secrets(".env", data, lower, index, func(found) bool {
		hit = true
		return false
	}, nil)
	return hit
}

// npmToken is an auth token line of an .npmrc.
var npmToken = regexp.MustCompile(`(?m)_authToken\s*=\s*([^\s$][^\s]*)`)

// Scan reads the text data of the file at p and returns its secrets, its dangerous calls
// (by the file's extension) and, for an .npmrc that holds a token, a sensitive-file hit,
// in the order of the file. Path's hits are not in it.
func Scan(p string, data []byte) []Hit {
	var hits []Hit
	lower := bytes.ToLower(data)
	var lines *lineIndex
	index := func() *lineIndex {
		if lines == nil {
			lines = newLineIndex(data)
		}
		return lines
	}
	lineOf := func(off int) int { return index().line(off) }
	// The cap counts listed hits; audit hits are counted by the caller, all of them.
	listed := 0
	full := func() bool { return listed >= MaxHitsPerFile }
	add := func(h Hit) {
		hits = append(hits, h)
		if !h.Audit {
			listed++
		}
	}

	secrets(p, data, lower, index, func(f found) bool {
		add(Hit{Kind: KindSecret, RuleID: f.rule.id, Title: f.rule.title, CWE: f.rule.cwe, Severity: f.rule.severity,
			Line: lineOf(f.match[0]), Fingerprint: f.fingerprint(p, data)})
		return !full()
	}, nil)
	if path.Base(p) == ".npmrc" {
		if m := npmToken.FindSubmatchIndex(data); m != nil {
			hits = append(hits, Hit{Kind: KindSensitive, RuleID: "npmrc-auth-token", Title: "npm credentials with an auth token",
				CWE: cweSensitiveFile, Severity: "high", Line: lineOf(m[0])})
		}
	}

	ext := strings.ToLower(path.Ext(p))
	goTest := ext == ".go" && strings.HasSuffix(p, "_test.go") // tests call what code should not, on purpose
	var rules []*callRule
	for i := range callRules {
		r := &callRules[i]
		if contains(r.exts, ext) && bytes.Contains(data, []byte(r.keyword)) && (r.file == nil || r.file.Match(data)) {
			rules = append(rules, r)
		}
	}
	if len(rules) == 0 {
		return hits
	}
	// masked has comments and the contents of strings blanked, code only comments; both
	// keep every offset and newline of data, so a line is the same span in all three.
	l := langOf(ext)
	masked, code := mask(data, l, false), mask(data, l, true)
	if lines == nil {
		lines = newLineIndex(data)
	}
	var rust *rustLines
	for k, from := range lines.starts {
		to := len(data)
		if k+1 < len(lines.starts) {
			to = lines.starts[k+1]
		}
		line := masked[from:to]
		for _, r := range rules {
			if !r.audit && full() { // audit hits are counted, all of them
				continue
			}
			src := line
			if r.raw {
				src = data[from:to]
			}
			if !bytes.Contains(src, []byte(r.keyword)) {
				continue
			}
			loc := r.re.FindSubmatchIndex(src)
			if loc == nil {
				continue
			}
			if r.raw {
				if len(loc) >= 4 && loc[2] >= 0 {
					loc[0] = loc[2] // the quoted path, not the indentation before it
				}
				if masked[from+loc[0]] != '"' {
					continue // a raw match must start a string, not sit in a comment or another string
				}
			}
			if r.check != nil {
				var c call
				if r.literal {
					typ := literalType(masked, from+loc[0])
					if typ == "" && bytes.Contains(data, []byte(`"crypto/tls"`)) {
						typ = "tls.Config" // elided, as in a []*tls.Config: the file uses TLS
					}
					c = call{name: typ, lang: l}
				} else if r.assign {
					rhs, closed := statement(code[from+loc[1]-1:min(len(code), from+loc[1]-1+maxCallBytes)], l)
					c = call{name: string(src[loc[0]:loc[1]]), args: []string{rhs}, closed: closed, lang: l}
				} else {
					c = parseCall(string(src[loc[0]:loc[1]]), code[from+loc[1]:min(len(code), from+loc[1]+maxCallBytes)], l)
				}
				if !r.check(c) {
					continue
				}
			}
			h := Hit{Kind: KindDangerous, RuleID: r.id, Title: r.title, CWE: r.cwe, Severity: r.severity, Line: k + 1, Audit: r.audit, InTest: goTest}
			if reason, ok := reviewed(data, code, lines.starts, k); ok {
				h.Reviewed, h.Reason = true, reason
			} else if l == langGo && reasonedNolint.Match(data[from:to]) {
				h.Suppressed, h.Reason = true, noteReason(reasonedNolint, data[from:to])
			}
			if l == langRust {
				if rust == nil {
					rust = newRustLines(data, code)
				}
				if k < len(rust.test) {
					h.InTest = rust.test[k]
					h.Documented = r.audit && rust.documented(r.id, k)
				}
			}
			add(h)
		}
	}
	return hits
}

// pairNear finds the second half of a pair within awsPairLines lines of line at (1-based):
// the first match of re whose group 1 can be a secret, as its span in data.
func pairNear(re *regexp.Regexp, data []byte, at int, lines *lineIndex) ([2]int, bool) {
	from := lines.starts[max(0, at-1-awsPairLines)]
	to := len(data)
	if end := at + awsPairLines; end < len(lines.starts) {
		to = lines.starts[end]
	}
	for _, m := range re.FindAllSubmatchIndex(data[from:to], -1) {
		if v := string(data[from+m[2] : from+m[3]]); pairValue(v) {
			return [2]int{from + m[2], from + m[3]}, true
		}
	}
	return [2]int{}, false
}

func overlaps(spans [][2]int, from, to int) bool {
	for _, s := range spans {
		if from < s[1] && s[0] < to {
			return true
		}
	}
	return false
}

func containsAny(data []byte, words []string) bool {
	for _, w := range words {
		if bytes.Contains(data, []byte(w)) {
			return true
		}
	}
	return false
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// lineIndex maps byte offsets to 1-based lines.
type lineIndex struct{ starts []int }

func newLineIndex(data []byte) *lineIndex {
	starts := []int{0}
	for i, c := range data {
		if c == '\n' {
			starts = append(starts, i+1)
		}
	}
	return &lineIndex{starts}
}

func (x *lineIndex) line(off int) int {
	lo, hi := 0, len(x.starts)
	for lo+1 < hi {
		mid := (lo + hi) / 2
		if x.starts[mid] <= off {
			lo = mid
		} else {
			hi = mid
		}
	}
	return lo + 1
}

// Binary says whether data looks binary: a NUL byte in its first 8000 bytes, as git
// decides.
func Binary(data []byte) bool {
	return bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0
}
