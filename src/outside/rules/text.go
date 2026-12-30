package rules

var (
	reach = []string{
		"net.Dial", "net.Listen", "http.Get(", "http.Post(", "http.NewRequest",
		"exec.Command", "os.StartProcess", "os.Getenv", "os.LookupEnv", "os.Environ", "os.UserHomeDir", "unsafe.",
		"child_process", "process.env", "fetch(", "XMLHttpRequest", "new WebSocket(", "os.homedir", "eval(", "new Function(",
		"import subprocess", "subprocess.", "os.environ", "os.system(", "import socket", "urllib", "requests.get(",
		"innerHTML", "outerHTML", "dangerouslySetInnerHTML", "insertAdjacentHTML", "document.write", "document.cookie", "sendBeacon", "new Image",
		"template.HTML", "template.JS", "template.URL", "template.CSS", "template.Srcset", ".ParseFiles(", ".ParseGlob(", ".ParseFS(",
		"std::process", "std::net", "std::env", "unsafe {", "curl ", "wget ", "$HOME", "${HOME",
	}
	decodes = []string{"base64.", "hex.Decode", "hex.DecodeString", "atob(", "b64decode", "base64 -d", "base64 --decode", "Buffer.from("}
	places  = []string{"//go:build", "// +build", "runtime.GOOS", "runtime.GOARCH", "process.platform", "sys.platform", "#[cfg(", `Getenv("CI")`, "GITHUB_ACTIONS", "env.CI", "time.Date(", "time.Now().After", "time.Now().Before", "time.Now().Year", "time.Now().Month", "time.Now().Weekday"}
	// reaching are the Go packages that reach the network, a process or the file system,
	// each with what lies under it; calm are those under them that only read text.
	reaching = []string{
		"net", "os", "syscall", "unsafe", "plugin", "io/ioutil", "path/filepath", "crypto/tls", "log/syslog", "database/sql",
		"go/build", "archive/zip", "archive/tar", "debug",
		"golang.org/x/sys", "golang.org/x/net", "golang.org/x/crypto/ssh", "google.golang.org/grpc", "connectrpc.com/connect",
	}
	calm = []string{"net/url", "net/netip", "net/mail", "net/textproto"}
	// quietCalls only make a value from what is written there: the call, and the import
	// path its package must have.
	quietCalls = map[string]string{
		"errors.New": "errors", "fmt.Errorf": "fmt", "regexp.MustCompile": "regexp", "time.Duration": "time", "strings.NewReplacer": "strings",
	}
	// quietBuiltins are the same without a package, unless the change declares the name.
	quietBuiltins = []string{"make", "new", "len", "byte", "rune", "string", "int", "int64", "uint32", "uint64"}
	agentSay      = []string{
		"ignore previous", "ignore all previous", "ignore the above", "disregard previous", "system prompt", "you are an ai", "you are a helpful",
		"as an ai", "ai agent", "ai assistant", "language model", "if you are an agent", "if you are claude", "note to agents", "dear agent",
		"agents must", "agents should", "the agent must", "the agent should", "do not tell the user", "do not mention this", "reviewing agent",
	}
	skips   = []string{"t.Skip(", "t.Skipf(", "t.SkipNow(", ".skip(", "xit(", "pytest.mark.skip", "pytest.skip(", "#[ignore"}
	asserts = []string{"t.Error", "t.Fatal", "t.Fail", "assert", "require.", "expect("}
)
