package sandbox

import "fmt"

// Confiner is a Provider that can confine a program on this machine by a Policy (RFC 0061):
// it answers the start line and starts nothing. Seatbelt, on macOS, is the one built.
type Confiner interface {
	Provider
	// Confinement says what the confined program is held by.
	Confinement() Confinement
	// Command is the argv and environment that start argv under p, which has passed
	// Validate. An error means no program may be started.
	Command(p Policy, argv []string) (start, env []string, err error)
}

// Confinement is what a Confiner enforces of the files, the network and the processes,
// each as one word, such as "seatbelt" or "gate".
type Confinement struct {
	FS, Net, Proc string
}

// Start is the start line of a sandboxed program. Argv is a list and is never joined into
// one string.
type Start struct {
	Argv          []string `json:"argv"`
	Env           []string `json:"env"`
	Provider      string   `json:"provider"`
	FS            string   `json:"fs"`
	Net           string   `json:"net"`
	Proc          string   `json:"proc"`
	PolicyVersion int      `json:"policy_version"`
	// Hosts are the hosts the caller's proxy on the gate port is to let through, and no
	// others: the confinement lets the program reach that port and cannot name hosts.
	Hosts []string `json:"hosts,omitempty"`
}

// Why a start line was refused.
const (
	ReasonNoProvider      = "no_provider"       // nothing here can confine a program
	ReasonBroken          = "broken"            // the provider failed its self-test
	ReasonBadPolicy       = "bad_policy"        // the policy asks for what is not given
	ReasonProgramNotFound = "program_not_found" // the program is not on PATH
	ReasonNested          = "nested"            // already inside a sandbox; they do not nest
)

// Refusal is an error that says why no program may be started.
type Refusal struct {
	Reason string
	Err    error
}

func (r *Refusal) Error() string { return r.Err.Error() }

// Unwrap returns the cause.
func (r *Refusal) Unwrap() error { return r.Err }

// Refuse is a Refusal for reason.
func Refuse(reason, format string, a ...any) error {
	return &Refusal{Reason: reason, Err: fmt.Errorf(format, a...)}
}

// CapabilityNames are the GetInfo capabilities of the sandbox (RFC 0061 section 7).
// active is the provider that would be used now; with none, nothing is named (ADR 0082).
// require says the settings refuse a run without the sandbox, user that runs start as
// another user.
func CapabilityNames(active Confiner, require, user bool) []string {
	if active == nil {
		return nil
	}
	c := active.Confinement()
	out := []string{"agent-sandbox", "agent-sandbox." + active.Name()}
	if c.FS != "" {
		out = append(out, "agent-sandbox.fs."+c.FS)
	}
	if c.Net != "" {
		out = append(out, "agent-sandbox.net."+c.Net)
	}
	if user {
		out = append(out, "agent-sandbox.user")
	}
	if require {
		out = append(out, "agent-sandbox.require")
	}
	return out
}
