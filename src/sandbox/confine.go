package sandbox

// Confiner is a Provider that can confine a program on this machine by a Policy (RFC 0061):
// it answers the start line and starts nothing. None is built yet.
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
	// Terminal is "own" when Argv starts ahto's launcher, which gives the program a
	// terminal of its own (RFC 0061 R3).
	Terminal string `json:"terminal"`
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
