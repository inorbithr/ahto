// Package secscan finds signals of risk in a repository's files without running them:
// secrets written into the code, calls that are often a flaw, and files that should not be
// in a repository at all (atlas/rfc/0009, step D). The rules are a curated list in Go,
// each with its source. A secret's value never leaves the package: a hit carries the rule,
// the line and a fingerprint (a hash), never the text matched.
package secscan

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"path"
	"regexp"
	"strings"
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
}

const (
	cweHardCoded    = "CWE-798" // Use of Hard-coded Credentials
	cweHardCodedKey = "CWE-321" // Use of Hard-coded Cryptographic Key
)

var secretRules = []secretRule{
	// gitleaks aws-access-token. An access key id is not the secret key, but it is never
	// written alone.
	{id: "aws-access-key-id", title: "AWS access key id", cwe: cweHardCoded, severity: "high",
		keywords: []string{"a3t", "akia", "asia", "abia", "acca"}, entropy: 3,
		re: regexp.MustCompile(`\b((?:A3T[A-Z0-9]|AKIA|ASIA|ABIA|ACCA)[A-Z2-7]{16})\b`)},
	// gitleaks github-pat, github-oauth, github-app-token and github-fine-grained-pat.
	{id: "github-pat", title: "GitHub personal access token", cwe: cweHardCoded, severity: "critical",
		keywords: []string{"ghp_"}, entropy: 3, re: regexp.MustCompile(`ghp_[0-9a-zA-Z]{36}`)},
	{id: "github-oauth", title: "GitHub OAuth access token", cwe: cweHardCoded, severity: "critical",
		keywords: []string{"gho_"}, entropy: 3, re: regexp.MustCompile(`gho_[0-9a-zA-Z]{36}`)},
	{id: "github-app-token", title: "GitHub App token", cwe: cweHardCoded, severity: "critical",
		keywords: []string{"ghu_", "ghs_"}, entropy: 3, re: regexp.MustCompile(`(?:ghu|ghs)_[0-9a-zA-Z]{36}`)},
	{id: "github-fine-grained-pat", title: "GitHub fine-grained personal access token", cwe: cweHardCoded, severity: "critical",
		keywords: []string{"github_pat_"}, entropy: 3, re: regexp.MustCompile(`github_pat_\w{82}`)},
	// gitleaks private-key: the header, at least 64 bytes of body, and the footer, so a
	// header quoted in code or docs is not a key.
	{id: "private-key", title: "Private key", cwe: cweHardCodedKey, severity: "critical",
		keywords: []string{"-----begin"},
		re:       regexp.MustCompile(`(?i)-----BEGIN[ A-Z0-9_-]{0,100}PRIVATE KEY(?: BLOCK)?-----[\s\S-]{64,}?KEY(?: BLOCK)?-----`)},
	// gitleaks slack-bot-token, slack-user-token, slack-app-token and slack-webhook-url.
	{id: "slack-bot-token", title: "Slack bot token", cwe: cweHardCoded, severity: "high",
		keywords: []string{"xoxb"}, entropy: 3, re: regexp.MustCompile(`xoxb-[0-9]{10,13}-[0-9]{10,13}[a-zA-Z0-9-]*`)},
	{id: "slack-user-token", title: "Slack user token", cwe: cweHardCoded, severity: "high",
		keywords: []string{"xoxp-", "xoxe-"}, entropy: 2, re: regexp.MustCompile(`xox[pe](?:-[0-9]{10,13}){3}-[a-zA-Z0-9-]{28,34}`)},
	{id: "slack-app-token", title: "Slack app-level token", cwe: cweHardCoded, severity: "high",
		keywords: []string{"xapp"}, entropy: 2, re: regexp.MustCompile(`(?i)xapp-\d-[A-Z0-9]+-\d+-[a-z0-9]+`)},
	{id: "slack-webhook-url", title: "Slack incoming webhook URL", cwe: cweHardCoded, severity: "medium",
		keywords: []string{"hooks.slack.com"},
		re:       regexp.MustCompile(`(?:https?://)?hooks\.slack\.com/(?:services|workflows|triggers)/[A-Za-z0-9+/]{43,56}`)},
	// gitleaks gcp-api-key: Google API keys (Maps, Firebase, Cloud).
	{id: "google-api-key", title: "Google API key", cwe: cweHardCoded, severity: "high",
		keywords: []string{"aiza"}, entropy: 4, re: regexp.MustCompile("\\b(AIza[\\w-]{35})(?:[`'\"\\s;]|\\\\[nr]|$)")},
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
// values with x, *, <name>, ${VAR} or {{ var }}.
func placeholder(v string) bool {
	l := strings.ToLower(v)
	for _, s := range []string{"example", "xxxx", "****", "<", "${", "{{", "%s", "your", "changeme", "placeholder", "dummy", "redacted"} {
		if strings.Contains(l, s) {
			return true
		}
	}
	return strings.HasPrefix(l, "http") || strings.HasPrefix(l, "/") || strings.HasPrefix(l, "$")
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
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)[:8])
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
	not                      *regexp.Regexp         // a line that also matches this is not a hit
	file                     *regexp.Regexp         // the file must also match this
	check                    func(rest string) bool // the text after the match must pass this
}

var (
	goExt     = []string{".go"}
	cExt      = []string{".c", ".h", ".cc", ".cpp", ".cxx", ".hpp", ".hh", ".hxx"}
	rustExt   = []string{".rs"}
	pythonExt = []string{".py", ".pyw"}
	jsExt     = []string{".js", ".jsx", ".mjs", ".cjs", ".ts", ".tsx", ".mts", ".cts"}
)

var callRules = []callRule{
	// Go, after gosec.
	{id: "go-unsafe", title: "unsafe package: memory safety is off (gosec G103)", cwe: "CWE-242", severity: "low", exts: goExt,
		keyword: "unsafe.", re: regexp.MustCompile(`\bunsafe\.(?:Pointer|Slice|SliceData|String|StringData|Add|Offsetof|Sizeof|Alignof)\b`)},
	{id: "go-exec-variable", title: "exec.Command with a non-constant argument: command injection (gosec G204)", cwe: "CWE-78", severity: "medium",
		exts: goExt, keyword: "exec.Command", re: regexp.MustCompile(`\bexec\.Command(Context)?\(`), check: goExecVariable},
	{id: "go-weak-hash-md5", title: "crypto/md5 is a broken hash (gosec G401, G501)", cwe: "CWE-328", severity: "low", exts: goExt,
		keyword: "crypto/md5", re: regexp.MustCompile(`"crypto/md5"`)},
	{id: "go-weak-hash-sha1", title: "crypto/sha1 is a broken hash (gosec G401, G505)", cwe: "CWE-328", severity: "low", exts: goExt,
		keyword: "crypto/sha1", re: regexp.MustCompile(`"crypto/sha1"`)},
	{id: "go-tls-insecure-skip-verify", title: "TLS certificate checks turned off (gosec G402)", cwe: "CWE-295", severity: "high", exts: goExt,
		keyword: "InsecureSkipVerify", re: regexp.MustCompile(`\bInsecureSkipVerify\s*:\s*true\b`)},
	{id: "go-math-rand-secret", title: "math/rand in code that makes tokens or secrets: predictable (gosec G404)", cwe: "CWE-338", severity: "medium",
		exts: goExt, keyword: "math/rand", re: regexp.MustCompile(`"math/rand(?:/v2)?"`),
		file: regexp.MustCompile(`(?i)\b\w*(?:token|secret|password|passwd|nonce|salt|session|apikey|api_key)\w*\b`)},
	// C and C++, after flawfinder.
	{id: "c-strcpy", title: "strcpy: no bound on the copy", cwe: "CWE-120", severity: "medium", exts: cExt, keyword: "strcpy",
		re: regexp.MustCompile(`\bstrcpy\s*\(`)},
	{id: "c-strcat", title: "strcat: no bound on the copy", cwe: "CWE-120", severity: "medium", exts: cExt, keyword: "strcat",
		re: regexp.MustCompile(`\bstrcat\s*\(`)},
	{id: "c-sprintf", title: "sprintf: no bound on the output", cwe: "CWE-120", severity: "medium", exts: cExt, keyword: "sprintf",
		re: regexp.MustCompile(`\bv?sprintf\s*\(`)},
	{id: "c-gets", title: "gets: always unbounded, removed from C11", cwe: "CWE-242", severity: "high", exts: cExt, keyword: "gets",
		re: regexp.MustCompile(`(?:^|[^\w.>])gets\s*\(`)},
	{id: "c-system", title: "system: runs a shell", cwe: "CWE-78", severity: "medium", exts: cExt, keyword: "system",
		re: regexp.MustCompile(`(?:^|[^\w.>])system\s*\(`)},
	{id: "c-popen", title: "popen: runs a shell", cwe: "CWE-78", severity: "medium", exts: cExt, keyword: "popen",
		re: regexp.MustCompile(`(?:^|[^\w.>])popen\s*\(`)},
	// Rust.
	{id: "rust-unsafe-block", title: "unsafe block: memory safety is off", cwe: "CWE-242", severity: "low", exts: rustExt, keyword: "unsafe",
		re: regexp.MustCompile(`\bunsafe\s*\{`)},
	{id: "rust-transmute", title: "mem::transmute: reinterprets bits as another type", cwe: "CWE-843", severity: "medium", exts: rustExt,
		keyword: "transmute", re: regexp.MustCompile(`\bmem::transmute\b|\btransmute\s*(?:::<[^>]*>)?\s*\(`)},
	// Python, after bandit.
	{id: "py-eval", title: "eval runs a string as code (bandit B307)", cwe: "CWE-95", severity: "high", exts: pythonExt, keyword: "eval",
		re: regexp.MustCompile(`(?:^|[^\w.])eval\s*\(`)},
	{id: "py-exec", title: "exec runs a string as code (bandit B102)", cwe: "CWE-95", severity: "high", exts: pythonExt, keyword: "exec",
		re: regexp.MustCompile(`(?:^|[^\w.])exec\s*\(`)},
	{id: "py-pickle-load", title: "pickle loads run code from the data (bandit B301)", cwe: "CWE-502", severity: "high", exts: pythonExt,
		keyword: "pickle", re: regexp.MustCompile(`\b(?:c?[pP]ickle|_pickle|dill)\.loads?\s*\(`)},
	{id: "py-subprocess-shell", title: "subprocess with shell=True: command injection (bandit B602)", cwe: "CWE-78", severity: "high",
		exts: pythonExt, keyword: "shell", re: regexp.MustCompile(`\bsubprocess\.\w+\s*\(.*\bshell\s*=\s*True\b`)},
	{id: "py-yaml-load", title: "yaml.load without a Loader builds any object (bandit B506)", cwe: "CWE-502", severity: "medium",
		exts: pythonExt, keyword: "yaml.load", re: regexp.MustCompile(`\byaml\.load\s*\(`), not: regexp.MustCompile(`Loader\s*=`)},
	// JavaScript and TypeScript, after eslint-plugin-security and react/no-danger.
	{id: "js-eval", title: "eval runs a string as code", cwe: "CWE-95", severity: "high", exts: jsExt, keyword: "eval",
		re: regexp.MustCompile(`(?:^|[^\w.$])eval\s*\(`)},
	{id: "js-new-function", title: "new Function runs a string as code", cwe: "CWE-95", severity: "medium", exts: jsExt, keyword: "Function",
		re: regexp.MustCompile(`\bnew\s+Function\s*\(`)},
	{id: "js-child-process-exec", title: "child_process exec runs a shell: command injection", cwe: "CWE-78", severity: "high", exts: jsExt,
		keyword: "exec", re: regexp.MustCompile(`(?:child_process\.|\bcp\.|(?:^|[^\w.$]))exec(?:Sync)?\s*\(`),
		file: regexp.MustCompile(`child_process`)},
	{id: "js-inner-html", title: "innerHTML assignment: cross-site scripting", cwe: "CWE-79", severity: "medium", exts: jsExt,
		keyword: "HTML", re: regexp.MustCompile(`\.(?:inner|outer)HTML\s*\+?=[^=]`)},
	{id: "js-dangerously-set-inner-html", title: "dangerouslySetInnerHTML: cross-site scripting", cwe: "CWE-79", severity: "medium",
		exts: jsExt, keyword: "dangerouslySetInnerHTML", re: regexp.MustCompile(`\bdangerouslySetInnerHTML\b`)},
}

// goExecVariable says whether the arguments after exec.Command( hold one that is not a
// string literal; rest starts with "Context" for exec.CommandContext, whose first argument
// is the context. A call that runs on to the next line is judged by what this line has.
func goExecVariable(rest string) bool {
	ctx := strings.HasPrefix(rest, "Context(")
	_, rest, _ = strings.Cut(rest, "(")
	var args []string
	depth, start, quote := 0, 0, byte(0)
	end := len(rest)
loop:
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		switch {
		case quote != 0:
			if c == '\\' && quote == '"' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '`':
			quote = c
		case c == '(' || c == '[' || c == '{':
			depth++
		case c == ')' || c == ']' || c == '}':
			if depth == 0 {
				end = i
				break loop
			}
			depth--
		case c == ',' && depth == 0:
			args = append(args, rest[start:i])
			start = i + 1
		}
	}
	args = append(args, rest[start:end])
	if ctx && len(args) > 0 {
		args = args[1:]
	}
	for _, a := range args {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		quoted := len(a) >= 2 && (a[0] == '"' || a[0] == '`') && a[len(a)-1] == a[0]
		if !quoted {
			return true
		}
	}
	return false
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

// npmToken is an auth token line of an .npmrc.
var npmToken = regexp.MustCompile(`(?m)_authToken\s*=\s*([^\s$][^\s]*)`)

// Scan reads the text data of the file at p and returns its secrets, its dangerous calls
// (by the file's extension) and, for an .npmrc that holds a token, a sensitive-file hit,
// in the order of the file. Path's hits are not in it.
func Scan(p string, data []byte) []Hit {
	var hits []Hit
	lower := bytes.ToLower(data)
	var lines *lineIndex
	lineOf := func(off int) int {
		if lines == nil {
			lines = newLineIndex(data)
		}
		return lines.line(off)
	}
	full := func() bool { return len(hits) >= MaxHitsPerFile }

	var spans [][2]int // the secrets of the specific rules, which the generic rule does not count again
	for _, r := range secretRules {
		if full() || (r.files != nil && !r.files(p)) || !containsAny(lower, r.keywords) {
			continue
		}
		for _, m := range r.re.FindAllSubmatchIndex(data, -1) {
			v := string(data[m[0]:m[1]])
			if len(m) >= 4 && m[2] >= 0 {
				v = string(data[m[2]:m[3]])
			}
			name := ""
			if r.byName && len(m) >= 6 && m[4] >= 0 {
				name, v = v, string(data[m[4]:m[5]])
			}
			if placeholder(v) || (r.entropy > 0 && Entropy(v) < r.entropy) {
				continue
			}
			if r.byName {
				if overlaps(spans, m[4], m[5]) {
					continue
				}
			} else {
				spans = append(spans, [2]int{m[0], m[1]})
			}
			fp := fingerprint(r.id, v)
			if r.byName {
				fp = fingerprint(r.id, p, strings.ToLower(name))
			}
			hits = append(hits, Hit{Kind: KindSecret, RuleID: r.id, Title: r.title, CWE: r.cwe, Severity: r.severity,
				Line: lineOf(m[0]), Fingerprint: fp})
			if full() {
				break
			}
		}
	}
	if path.Base(p) == ".npmrc" {
		if m := npmToken.FindSubmatchIndex(data); m != nil {
			hits = append(hits, Hit{Kind: KindSensitive, RuleID: "npmrc-auth-token", Title: "npm credentials with an auth token",
				CWE: cweSensitiveFile, Severity: "high", Line: lineOf(m[0])})
		}
	}

	ext := strings.ToLower(path.Ext(p))
	if ext == ".go" && strings.HasSuffix(p, "_test.go") {
		return hits // tests call what code should not, on purpose
	}
	var rules []*callRule
	for i := range callRules {
		r := &callRules[i]
		if contains(r.exts, ext) && bytes.Contains(data, []byte(r.keyword)) && (r.file == nil || r.file.Match(data)) {
			rules = append(rules, r)
		}
	}
	if len(rules) > 0 {
		hash := contains(pythonExt, ext) // # starts a comment
		n := 0
		for line := range bytes.Lines(data) {
			n++
			if full() {
				break
			}
			t := bytes.TrimSpace(line)
			if bytes.HasPrefix(t, []byte("//")) || bytes.HasPrefix(t, []byte("/*")) || bytes.HasPrefix(t, []byte("*")) ||
				(hash && bytes.HasPrefix(t, []byte("#"))) {
				continue
			}
			for _, r := range rules {
				if !bytes.Contains(line, []byte(r.keyword)) {
					continue
				}
				loc := r.re.FindIndex(line)
				if loc == nil || (r.not != nil && r.not.Match(line)) {
					continue
				}
				if r.check != nil {
					// The text from the name of the call: "Command(..." or "CommandContext(...".
					i := bytes.Index(line[loc[0]:], []byte("Command"))
					if i < 0 || !r.check(string(line[loc[0]+i+len("Command"):])) {
						continue
					}
				}
				hits = append(hits, Hit{Kind: KindDangerous, RuleID: r.id, Title: r.title, CWE: r.cwe, Severity: r.severity, Line: n})
			}
		}
	}
	return hits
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
