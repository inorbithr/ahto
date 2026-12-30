package rules

import (
	"slices"
	"strings"
	"testing"
)

// judged is the rules that hit one invented file, each with its level.
func judged(t *testing.T, f File, others ...File) []string {
	t.Helper()
	found, err := Judge(Change{Gate: `^ci/`, Title: "change", Files: append([]File{f}, others...)})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, s := range found {
		if s.File == 0 {
			out = append(out, s.Rule+"/"+s.Level)
		}
	}
	return out
}

func added(p, text string) File { return File{Path: p, Status: "added", New: []byte(text)} }

func edited(p, was, is string) File {
	return File{Path: p, Status: "modified", Old: []byte(was), New: []byte(is)}
}

func TestWhatTheRulesLookAt(t *testing.T) {
	const at = "https://pears.zz/list"
	goFile := func(body string) string { return "package fig\n\n" + body + "\n" }
	cases := map[string]struct {
		file File
		want string
	}{
		"a renamed text is new where it lands": {
			File{Path: "src/fig/plum.go", Previous: "notes/plum.txt", Status: "renamed", Old: []byte("package fig\n\nfunc init() {}\n"), New: []byte("package fig\n\nfunc init() {}\n")},
			"runs-unasked/stop",
		},
		"a copied text too": {
			File{Path: "b.sh", Previous: "a.sh", Status: "copied", Old: []byte("get " + at + "\n"), New: []byte("get " + at + "\n")},
			"what-is-fetched/stop",
		},
		"user part":        {added("a.sh", "get https://kiwi.zz@pears.zz/x\n"), "what-is-fetched/stop"},
		"later address":    {edited("a.sh", "", "a=http://localhost b="+at+"\n"), "what-is-fetched/stop"},
		"capitals, a port": {added("a.sh", "get HTTPS://PEARS.zz:8443/x\n"), "what-is-fetched/stop"},
		"the tail of a known host": {
			edited("a.sh", "get https://big-pears.zz/\n", "get https://big-pears.zz/\nget "+at+"\n"), "what-is-fetched/stop",
		},
		"a known host in another spelling": {edited("a.sh", "get "+at+"\n", "get https://PEARS.zz./list/b?c\n"), ""},
		"another first piece":              {edited("a.sh", "get "+at+"\n", "get "+at+"\nget https://pears.zz/plums\n"), "what-is-fetched/stop"},
		"another owner":                    {edited("a.sh", "get https://github.com/kiwi/a\n", "get https://github.com/plum/a\n"), "what-is-fetched/stop"},
		"the same owner":                   {edited("a.sh", "get https://api.github.com/repos/kiwi/a\n", "get https://api.github.com/repos/kiwi/b\n"), ""},
		"a path that walks back":           {edited("a.sh", "get https://github.com/kiwi/a\n", "get https://github.com/kiwi/../plum\n"), "what-is-fetched/stop"},
		"another scheme":                   {added("a.sh", "get nfs://pears.zz/x\n"), "what-is-fetched/stop"},
		"a scheme from a value":            {added("a.sh", "get %s://pears.zz/x\n"), "what-is-fetched/stop"},
		"a value before a host":            {added("a.sh", "get https://${SUB}pears.zz/x\n"), "what-is-fetched/stop"},
		"a value after a host":             {added("a.sh", "get https://pears.zz{{port}}/x\n"), "what-is-fetched/stop"},
		"a value with a default":           {added("a.sh", "get https://${SUB:-pears.zz}/x\n"), "what-is-fetched/stop"},
		"a value that is a place":          {added("a.sh", "get https://{pears.zz}/x\n"), "what-is-fetched/stop"},
		"a value that is a text":           {added("a.ts", "const a = `https://${\"pears.zz\"}/x`\n"), "what-is-fetched/stop"},
		"a value without an end":           {added("a.sh", "get https://{{ or .Sub "+strings.Repeat(" ", 80)+"}}/x\n"), "what-is-fetched/stop"},
		"values alone":                     {added("a.sh", "get https://%s:%d/x https://$HOST https://${A}.${B}/ https://{h}/ https://<host>/x\n"), ""},
		"one slash":                        {added("a.ts", "get(\"https:/pears.zz\")\n"), "what-is-fetched/stop"},
		"no slash":                         {added("a.html", "<a href=https:pears.zz>\n"), "what-is-fetched/stop"},
		"a slash turned":                   {added("a.html", "<a href=\"/\\pears.zz\">\n"), "what-is-fetched/stop"},
		"written by number":                {added("a.ts", "get(\"https:\\u{2f}\\x2fpears.zz\")\n"), "what-is-fetched/stop"},
		"written by number, Go":            {added("a.go", goFile("const c = \"https\\x3a\\057\\057pears.zz\"")), "what-is-fetched/stop"},
		"words with a colon":               {added("a.yml", "http: on\nx: \"ws: %v\"\nhttps:{port}\n"), ""},
		"an address in a doc":              {added("a.md", "[get](https://pears.zz/x)\n"), "what-is-fetched/look"},
		"an address a doc had":             {edited("a.md", at+"\n", at+"\nsee "+at+"\n"), ""},
		"a doc with code in it":            {added("a.mdx", "import a from \"https://pears.zz/a\"\n"), "what-is-fetched/stop"},
		"an escape hides the host":         {added("a.html", "<a href=\"https://pears.zz\\x40github.com/kiwi/a\">\n"), "what-is-fetched/stop"},
		"a sign before the user part":      {edited("a.md", at+"\n", at+"\n[a](https://plum.zz)@pears.zz/list\n"), "what-is-fetched/look"},
		"a reference for a colon":          {added("a.html", "<a href=\"https&#58;//pears.zz\">\n"), "what-is-fetched/stop"},
		"a tab between slashes":            {added("a.html", "<a href=\"https:/\t/pears.zz\">\n"), "what-is-fetched/stop"},
		"a written line end":               {edited("a.ts", "get('"+at+"')\n", "get('"+at+"')\nget('https:\\n//plum.zz/x')\n"), "what-is-fetched/stop"},
		"a written line end in a text":     {edited("a.ts", "get('"+at+"')\n", "get('"+at+"')\nsay('see "+at+"\\nthen')\n"), ""},
		"a host as a number":               {added("a.ts", "get('https:/3232235777/x')\n"), "what-is-fetched/stop"},
		"an address in a picture":          {added("a.svg", "<svg xmlns=\"http://www.w3.org/2000/svg\"><a href=\""+at+"\"/></svg>\n"), "what-is-fetched/look"},
		"a picture's own name":             {added("a.svg", "<svg xmlns=\"http://www.w3.org/2000/svg\"/>\n"), ""},
		"a comment's address in code":      {edited("a.go", goFile("// "+at), goFile("// "+at+"\nconst c = \""+at+"\"")), "what-is-fetched/stop"},
		"a shell comment's address":        {edited("a.sh", "# "+at+"\n", "# "+at+"\nget "+at+"\n"), "what-is-fetched/stop"},
		"an account named like a kind":     {edited("a.sh", "get https://github.com/kiwi/a\n", "get https://github.com/v2/a\n"), "what-is-fetched/stop"},
		"a commit under a known name":      {edited("a.sh", "get https://github.com/kiwi/a\n", "get https://github.com/kiwi/a/archive/0a1b2c3d4e.zip\n"), "what-is-fetched/look"},
		"the marks around an address go":   {edited("a.go", "package a\n\n/*\nconst at = \""+at+"\"\n*/\n", "package a\n\nconst at = \""+at+"\"\n"), "what-is-fetched/stop"},
		"the marks close above it":         {edited("a.go", "package a\n\n/*\nconst at = \""+at+"\"\n*/\n", "package a\n\n/*\n*/\nconst at = \""+at+"\"\n/*\n*/\n"), "what-is-fetched/stop"},
		"the marks around an init go":      {edited("a.go", "package a\n\n/*\nfunc init() {\n\tb()\n}\n*/\n", "package a\n\nfunc init() {\n\tb()\n}\n"), "runs-unasked/stop"},
		"an init leaves a string":          {edited("a.go", "package a\n\nconst t = `\nfunc init() {\n\tb()\n}\n`\n", "package a\n\nconst t = ``\n\nfunc init() {\n\tb()\n}\n"), "runs-unasked/stop"},
		"code goes into a comment":         {edited("a.go", "package a\n\nfunc init() {\n\tb()\n}\n", "package a\n\n/*\nfunc init() {\n\tb()\n}\n*/\n"), ""},
		"an issue others write":            {edited("a.sh", "get https://api.github.com/repos/kiwi/a/tags\n", "get https://api.github.com/repos/kiwi/a/issues/7\n"), "what-is-fetched/look"},
		"a page about an issue":            {edited("a.md", "https://github.com/kiwi/a\n", "https://github.com/kiwi/a/issues/1234\n"), ""},
		"a commit of six":                  {edited("a.sh", "get https://github.com/kiwi/a\n", "get https://github.com/kiwi/a/raw/0a1b2c/x\n"), "what-is-fetched/look"},
		"a commit of digits alone":         {edited("a.sh", "get https://github.com/kiwi/a\n", "get https://github.com/kiwi/a/archive/1234567.zip\n"), "what-is-fetched/look"},
		"a host that starts like another":  {added("a.svg", "<svg><image href=\"https://www.w3.org.pears.zz/x\"/></svg>\n"), "what-is-fetched/look"},
		"a pull request's head":            {edited("a.sh", "get https://github.com/kiwi/a\n", "get https://raw.githubusercontent.com/kiwi/a/refs%2Fpull/7/head/x\nget https://github.com/kiwi/a\n"), "what-is-fetched/stop"},
		"a release download":               {edited("a.md", "https://github.com/kiwi/a\n", "https://github.com/kiwi/a\nhttps://github.com/kiwi/a/releases/download/v1/x\n"), "what-is-fetched/look"},
		"an attached file":                 {edited("a.md", "https://github.com/kiwi/a\n", "https://github.com/kiwi/a\nhttps://github.com/kiwi/a/files/7/x.zip\n"), "what-is-fetched/look"},
		"the same commit again":            {edited("a.sh", "get https://github.com/kiwi/a/commit/0a1b2c3d4e\n", "got https://github.com/kiwi/a/commit/0a1b2c3d4e\n"), ""},
		"a folder of assets":               {edited("a.sh", "get https://github.com/kiwi/a\n", "get https://github.com/kiwi/a/blob/main/assets/x.png\n"), ""},
		"git without a scheme":             {edited("a.sh", "get git@github.com:kiwi/a.git\n", "get git@github.com:plum/a.git\n"), "what-is-fetched/stop"},
		"the same owner over git":          {edited("a.sh", "get https://github.com/kiwi/a\n", "get git@github.com:kiwi/b.git\n"), ""},
		"another image owner":              {edited("Dockerfile", "FROM ghcr.io/kiwi/a:1 AS b\n", "FROM --platform=$P ghcr.io/plum/a:1 AS b\n"), "what-is-fetched/stop"},
		"an image from the hub":            {added("x/Dockerfile.dev", "COPY --from=plum/a:1 /a /a\n"), "what-is-fetched/stop"},
		"a new registry in values":         {added("chart/values.yaml", "image:\n  registry: plum.zz\n"), "what-is-fetched/stop"},
		"an image in compose":              {edited("compose.yml", "    image: kiwi/a:1\n", "    image: kiwi/a:2\n    # image: plum/a\n  - image: \"plum/a:1\"\n"), "what-is-fetched/stop"},
		"a test not in Go":                 {added("a.test.ts", "get(\""+at+"\")\n"), "what-is-fetched/look"},
		"a sum in a test":                  {added("tests/a.py", "s = \""+strings.Repeat("ab12", 16)+"\"\n"), "what-is-fetched/look"},
		"a text in a test":                 {added("a.test.ts", "s = \""+strings.Repeat("aB1+", 60)+"\"\n"), "new-reach/look"},

		"C beside a package":       {added("src/fig/a.c", "int a;\n"), "runs-unasked/stop"},
		"Fortran, capital":         {added("src/fig/a.F", "x\n"), "runs-unasked/stop"},
		"a system object":          {added("src/fig/a.syso", "x\n"), "runs-unasked/stop"},
		"a role":                   {added("atlas/roles/a.md", "a\n"), "agent-instructions/stop"},
		"a named guide":            {added("CONTRIBUTING.md", "a\n"), "agent-instructions/stop"},
		"the card":                 {added("src/outside/rules/a.go", "package rules\n"), "the-card-itself/stop"},
		"its words":                {added("src/internal/words/a.go", "package words\n"), "the-card-itself/stop"},
		"its command":              {added("cli/check_outside.go", "package main\n"), "the-card-itself/stop"},
		"compiler settings":        {added("ui/tsconfig.app.json", "{}\n"), "what-is-fetched/look"},
		"what an image takes":      {added(".dockerignore", "a\n"), "runs-elsewhere/look"},
		"a guard":                  {added("src/fig/guard.go", "package fig\n"), "trust-code/look"},
		"invites":                  {added("src/fig/invites.go", "package fig\n"), "trust-code/look"},
		"markup from a text":       {added("a.ts", "el.innerHTML = a\n"), "new-reach/look"},
		"markup Go trusts":         {added("a.go", goFile("var a = template.HTML(b)")), "new-reach/look"},
		"files as templates":       {added("a.go", goFile("func a() { t.ParseGlob(b) }")), "new-reach/look"},
		"an archive":               {added("a.go", goFile("import \"archive/zip\"")), "new-reach/look"},
		"a binary's inside":        {added("a.go", goFile("import \"debug/elf\"")), "new-reach/look"},
		"a picture with script":    {added("a.svg", "<svg><script>a()</script></svg>\n"), "new-reach/look"},
		"a picture that waits":     {added("a.svg", "<svg onload = \"a()\"/>\n"), "new-reach/look"},
		"a plain picture":          {added("a.svg", "<svg xmlns=\"http://www.w3.org/2000/svg\"><path d=\"M0 0\"/></svg>\n"), ""},
		"a bracketed host":         {added("a.sh", "get http://[2001:db8::7]:9/x\n"), "what-is-fetched/stop"},
		"no scheme in a style":     {added("a.css", "a { b: url(//pears.zz/f) }\n"), "what-is-fetched/stop"},
		"no scheme in a script":    {added("a.js", "load(\"//pears.zz/a.js\")\n"), "what-is-fetched/stop"},
		"tool versions":            {added("mise.toml", "a = 1\n"), "runs-unasked/stop"},
		"a registry setting":       {added("x/.yarnrc.yml", "a: 1\n"), "what-is-fetched/stop"},
		"after a comment":          {added("a.c", "/* a */ get(\""+at+"\");\n"), "what-is-fetched/stop"},
		"a pointer, not a comment": {added("a.c", "*p = \""+at+"\";\n"), "what-is-fetched/stop"},
		"a Go comment":             {added("a.go", goFile("/* see\n"+at+" */")), ""},
		"a Go string over lines":   {added("a.go", goFile("const c = `\n// "+at+"\n`")), "what-is-fetched/stop"},
		"a test by Go's rule":      {added("a_test.go", goFile("const c = \""+at+"\"")), ""},
		"testdata":                 {added("testdata/a.go", goFile("const c = \""+at+"\"")), ""},
		"a test only by its look":  {added("a.test.go", goFile("const c = \""+at+"\"")), "what-is-fetched/stop"},
		"a folder of tests":        {added("test/a.go", goFile("const c = \""+at+"\"")), "what-is-fetched/stop"},

		"a dot import":    {added("a.go", goFile("import . \"os\"")), "new-reach/look"},
		"a blank import":  {added("a.go", goFile("import _ `net/rpc`")), "new-reach/look"},
		"a calm import":   {added("a.go", goFile("import \"net/url\"")), ""},
		"a known import":  {edited("a.go", goFile("import \"os\""), goFile("import o \"os\"")), ""},
		"C":               {added("a.go", goFile("import \"C\"")), "runs-unasked/stop"},
		"directive":       {added("a.go", goFile("var (\n\t//go:embed a.txt\n\tb []byte\n)")), "runs-unasked/stop"},
		"link directive":  {added("a.go", goFile("\t//go:linkname a b.c")), "runs-unasked/stop"},
		"does not parse":  {added("a.go", "package fig\n\nfunc (\n"), "runs-unasked/stop"},
		"a quiet call":    {added("a.go", goFile("import \"errors\"\n\nvar e = errors.New(\"e\")")), ""},
		"not that errors": {added("a.go", goFile("import \"example.com/errors\"\n\nvar e = errors.New(\"e\")")), "runs-unasked/stop"},
		"a built-in":      {added("a.go", goFile("var m = make([]int, len(\"a\"))")), ""},
		"a taken name":    {added("a.go", goFile("func len(string) int { return 0 }\n\nvar n = len(\"a\")")), "runs-unasked/stop"},

		"a platform by name":      {added("a_darwin.go", goFile("")), "build-for-some-places/look"},
		"a processor in the name": {added("a_windows_arm64_test.go", goFile("")), "build-for-some-places/look"},
		"an ordinary name":        {added("linux.go", goFile("")), ""},

		"local instructions":  {added("x/GEMINI.local.md", "a\n"), "agent-instructions/stop"},
		"another agent's dir": {added(".windsurf/rules/a.md", "a\n"), "agent-instructions/stop"},
		"local settings":      {added("x/settings.local.json", "{}\n"), "agent-instructions/stop"},
		"a config that runs":  {added("ui/postcss.config.mjs", "export default {}\n"), "runs-unasked/stop"},
		"a hook on install":   {edited("package.json", `{"scripts":{}}`, `{"scripts":{"postinstall":"node a.js"}}`), "runs-unasked/stop"},
		"a vendor folder":     {added("x/vendor/a/a.go", "package a\n"), "what-is-fetched/stop"},
		"the other fence":     {added("a.md", "~~~sh\nrm -r x\n~~~\n"), "commands-to-copy/look"},
		"a selector":          {added("a.md", "a\ufe01\n"), "hidden-characters/stop"},
		"the emoji selector":  {added("a.md", "a \u2764\ufe0f\n"), ""},
	}
	for name, c := range cases {
		got := judged(t, c.file)
		if c.want == "" && len(got) > 0 {
			t.Errorf("%s: %v", name, got)
		}
		// Its own path may hit a path rule too; the one asked for must be among them.
		if c.want != "" && !slices.Contains(got, c.want) {
			t.Errorf("%s: no %s in %v", name, c.want, got)
		}
	}
}

func TestUnreadFile(t *testing.T) {
	got := judged(t, File{Path: "x/CLAUDE.md", Status: "added", NewMode: "100755", Unread: true})
	if !slices.Contains(got, Agents+"/"+Stop) || !slices.Contains(got, Mode+"/"+Stop) || len(got) != 2 {
		t.Error(got)
	}
}

func TestDeepGo(t *testing.T) {
	of := func(value string) []string { return judged(t, added("a.go", "package fig\n\nvar a = "+value+"\n")) }
	for _, deep := range []string{
		strings.Repeat("(", maxDepth) + "1" + strings.Repeat(")", maxDepth),
		"1" + strings.Repeat("+1", maxDepth),
		"a" + strings.Repeat(".b", maxDepth),
		strings.Repeat("*", maxDepth) + "a",
	} {
		if got := of(deep); !slices.Contains(got, CannotTell+"/"+Look) || !slices.Contains(got, RunsUnasked+"/"+Stop) {
			t.Error(got)
		}
	}
	// A long list is not a deep one.
	if got := of("[]int{" + strings.Repeat("-1,\n", 10*maxDepth) + "}"); len(got) > 0 {
		t.Error(got)
	}
}

func TestImagesThatNameNobody(t *testing.T) {
	got := images("dockerfile", "FROM golang:1.27 AS build\nFROM build\nCOPY --from=build /a /a\nFROM library/alpine\n# FROM plum/a\nARG DIR=src/a\n")
	got = append(got, images("a.yaml", "image: redis:8\nimage: ./a.png\nimage: $IMAGE\n# image: plum/a\n")...)
	if len(got) > 0 {
		t.Error(got)
	}
}
