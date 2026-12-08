package history

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/agent"
)

// Config is the baseline every arm runs under, written from the code's own settings so the
// published page cannot drift from what the bench does. `bench history config` prints it;
// `bench history report -json -mcp URL` puts it in the site's document.
type Config struct {
	Model          string      `json:"model"`
	MaxTurns       int         `json:"max_turns"`
	TimeoutSeconds int         `json:"timeout_seconds"`
	RunUSD         string      `json:"run_usd_limit"`
	BaseSystem     string      `json:"base_system_prompt"`
	Prompt         string      `json:"prompt_example"`
	Arms           []ArmConfig `json:"arms"`
	Pricing        Pricing     `json:"pricing"`
	AhtoTools      []ToolDef   `json:"ahto_tools,omitempty"`
	AhtoNotes      string      `json:"ahto_instructions,omitempty"` // what ahto's MCP tells a client on connecting
}

// ArmConfig is one arm's settings.
type ArmConfig struct {
	Arm          string   `json:"arm"`
	BuiltinTools []string `json:"builtin_tools"` // the claude CLI's own tools the arm has; none for ahto_only
	Allowed      []string `json:"allowed"`
	Denied       []string `json:"denied"`
	Sandbox      bool     `json:"sandbox"`
	AhtoTools    string   `json:"ahto_tools"` // "" or the MCP view the arm lists
	AppendSystem string   `json:"append_system_prompt"`
	WorkDir      string   `json:"work_dir"`
}

// Pricing is how a run's dollars are priced: by the claude CLI, from the tokens of every
// model call of the run. Rates are what the runs' own costs imply (Fit), when there are runs.
type Pricing struct {
	Source string `json:"source"`
	Fit    *Rates `json:"fit,omitempty"`
}

// Rates are dollars per million tokens: input is the uncached input and the tokens written
// to the cache together, which the runs' usage reports as one number.
type Rates struct {
	Input      float64 `json:"input_per_mtok"`
	Output     float64 `json:"output_per_mtok"`
	CacheRead  float64 `json:"cache_read_per_mtok"`
	MaxErrorUS float64 `json:"max_error_usd"` // the largest gap between a run's cost and the fit
	Runs       int     `json:"runs"`
}

// ToolDef is a tool of ahto's MCP, as the arms' model sees it.
type ToolDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	ReadOnly    bool            `json:"read_only"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
}

// baseSystem says what the bench does not set: the claude CLI's default system prompt is
// the base of every arm, and its text is not in this repository.
const baseSystem = "The claude CLI's default system prompt, which lists the arm's tools; the bench appends " +
	"append_system_prompt to it. The text and the CLI's version are not recorded in the runs."

// ArmConfigs are the arms' settings, from the constants run.go builds each arm's task from.
func ArmConfigs() []ArmConfig {
	return []ArmConfig{
		{Arm: FilesGit, BuiltinTools: slices.Clone(filesTools), Allowed: slices.Clone(filesTools), Denied: slices.Clone(filesDeny),
			Sandbox: true, WorkDir: "a clean clone at the pin, one per repository"},
		{Arm: FilesGitAhto, BuiltinTools: slices.Clone(filesTools), Allowed: append(slices.Clone(filesTools), "mcp__ahto"),
			Denied:  append(slices.Clone(filesDeny), "every ahto tool that writes (read-only is the tool's own annotation)"),
			Sandbox: true, AhtoTools: ahtoGroups, AppendSystem: bothSystem, WorkDir: "a clean clone at the pin, one per repository"},
		{Arm: AhtoOnly, BuiltinTools: []string{}, Allowed: []string{"mcp__ahto"},
			Denied:    []string{"every ahto tool that writes (read-only is the tool's own annotation)"},
			AhtoTools: ahtoGroups, AppendSystem: ahtoSystem, WorkDir: "one empty folder"},
	}
}

// BuildConfig is the baseline for recs' model, with the rates the runs imply and, when tools
// is not nil, ahto's tool list.
func BuildConfig(recs []Record, tools []ToolDef, notes string) Config {
	c := Config{
		Model: agent.ClaudeSonnet, MaxTurns: defaultMaxTurns, TimeoutSeconds: int(defaultTimeout / time.Second),
		RunUSD: "none", BaseSystem: baseSystem, Arms: ArmConfigs(), AhtoTools: tools, AhtoNotes: notes,
		Pricing: Pricing{Source: "total_cost_usd, as the claude CLI prices the tokens of every model call of the run"},
	}
	if len(recs) > 0 {
		var models []string
		for _, r := range recs {
			if !contains(models, r.Model) {
				models = append(models, r.Model)
			}
		}
		sort.Strings(models)
		c.Model = strings.Join(models, ",")
		c.Pricing.Fit = FitRates(recs)
	}
	if ts, err := LoadTasks(""); err == nil {
		for _, t := range ts {
			if t.Family == Cross && t.Kind == SharedPeople {
				c.Prompt = t.Prompt()
			}
		}
	}
	return c
}

// FitRates is the least-squares rates that turn each run's tokens into its recorded cost, or
// nil when the runs do not pin three (fewer than three, or tokens that move together).
func FitRates(recs []Record) *Rates {
	var a [3][4]float64 // normal equations with the right side in column 3
	for _, r := range recs {
		x := [3]float64{float64(r.Usage.InputTokens), float64(r.Usage.OutputTokens), float64(r.Usage.CachedTokens)}
		for i := range x {
			for j := range x {
				a[i][j] += x[i] * x[j]
			}
			a[i][3] += x[i] * r.Usage.CostUSD
		}
	}
	for i := range 3 { // Gauss-Jordan
		p := i
		for k := i + 1; k < 3; k++ {
			if abs(a[k][i]) > abs(a[p][i]) {
				p = k
			}
		}
		if abs(a[p][i]) < 1e-9 {
			return nil
		}
		a[i], a[p] = a[p], a[i]
		for j := i + 1; j < 4; j++ {
			a[i][j] /= a[i][i]
		}
		a[i][i] = 1
		for k := range 3 {
			if k == i {
				continue
			}
			for j := i + 1; j < 4; j++ {
				a[k][j] -= a[k][i] * a[i][j]
			}
			a[k][i] = 0
		}
	}
	f := &Rates{Input: round(a[0][3]*1e6, 3), Output: round(a[1][3]*1e6, 3), CacheRead: round(a[2][3]*1e6, 3), Runs: len(recs)}
	for _, r := range recs {
		got := (float64(r.Usage.InputTokens)*a[0][3] + float64(r.Usage.OutputTokens)*a[1][3] + float64(r.Usage.CachedTokens)*a[2][3])
		f.MaxErrorUS = max(f.MaxErrorUS, abs(got-r.Usage.CostUSD))
	}
	f.MaxErrorUS = round(f.MaxErrorUS, 6)
	return f
}

func abs(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

// ToolDefs are the tools of ahto's MCP at endpoint, in the view the ahto arms list.
func ToolDefs(ctx context.Context, endpoint string) ([]ToolDef, string, error) {
	u, err := withParam(endpoint, "tools", ahtoGroups, true)
	if err != nil {
		return nil, "", err
	}
	tools, notes, err := serveTools(ctx, u)
	if err != nil {
		return nil, "", err
	}
	defs := []ToolDef{}
	for _, t := range tools {
		d := ToolDef{Name: t.Name, Description: t.Description, ReadOnly: t.Annotations != nil && t.Annotations.ReadOnlyHint}
		if t.InputSchema != nil {
			d.InputSchema, _ = json.Marshal(t.InputSchema)
		}
		defs = append(defs, d)
	}
	sort.Slice(defs, func(i, j int) bool { return defs[i].Name < defs[j].Name })
	return defs, notes, nil
}

// Markdown is the configuration as the bench docs print it.
func (c Config) Markdown() string {
	var b strings.Builder
	w := func(f string, a ...any) { _, _ = fmt.Fprintf(&b, f, a...) }
	w("- Model: `%s`\n- Tool rounds per run (`--max-turns`): %d\n- Time per run: %d s\n- Dollar limit per run (`--max-budget-usd`): %s\n", c.Model, c.MaxTurns, c.TimeoutSeconds, c.RunUSD)
	w("- Base system prompt: %s\n- Cost: %s.\n", c.BaseSystem, c.Pricing.Source)
	if f := c.Pricing.Fit; f != nil {
		w("  The %d runs' own costs fit $%.1f per million input tokens (uncached and cache-write together), $%.1f per million output tokens and $%.2f per million cache-read tokens, to within $%g a run.\n",
			f.Runs, f.Input, f.Output, f.CacheRead, f.MaxErrorUS)
	}
	w("\nEvery arm gets the same prompt, word for word. The shared_people question reads:\n\n```text\n%s```\n", c.Prompt)
	b.WriteString(c.ArmsMarkdown())
	if len(c.AhtoTools) > 0 {
		w("\n### ahto's tool definitions (the core view)\n\nInstructions ahto's MCP gives the model on connecting: %s\n\n", c.AhtoNotes)
		for _, t := range c.AhtoTools {
			w("- `%s`%s: %s\n", t.Name, map[bool]string{true: "", false: " (writes, denied)"}[t.ReadOnly], strings.ReplaceAll(t.Description, "\n", " "))
		}
	}
	return b.String()
}

// ArmsMarkdown is the arms' sections: the part of the page the docs test holds to the code.
func (c Config) ArmsMarkdown() string {
	var b strings.Builder
	w := func(f string, a ...any) { _, _ = fmt.Fprintf(&b, f, a...) }
	for _, a := range c.Arms {
		w("\n### %s\n\n- Claude Code tools (`--tools`): %s\n- Allowed: %s\n- Denied: %s\n- Command sandbox: %t\n- Works in: %s\n", a.Arm, list(a.BuiltinTools), list(a.Allowed), list(a.Denied), a.Sandbox, a.WorkDir)
		if a.AhtoTools != "" {
			w("- ahto's MCP view: `?tools=%s`\n", a.AhtoTools)
		}
		if a.AppendSystem != "" {
			w("- Appended to the system prompt:\n\n```text\n%s\n```\n", a.AppendSystem)
		} else {
			w("- Appended to the system prompt: nothing\n")
		}
	}
	return b.String()
}

func list(s []string) string {
	if len(s) == 0 {
		return "none"
	}
	return "`" + strings.Join(s, "`, `") + "`"
}

// cmdConfig prints the baseline: the docs' Markdown, or the JSON the report embeds.
func cmdConfig(ctx context.Context, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("config", flag.ContinueOnError)
	in := fs.String("in", "", "runs, whose model and costs give the model and the fitted rates")
	mcpURL := fs.String("mcp", "", "ahto's MCP, to list the tool definitions the ahto arms see")
	asJSON := fs.Bool("json", false, "write JSON, not Markdown")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var recs []Record
	if *in != "" {
		var err error
		if recs, err = ReadRecords(*in); err != nil {
			return err
		}
	}
	var defs []ToolDef
	var notes string
	if *mcpURL != "" {
		var err error
		if defs, notes, err = ToolDefs(ctx, *mcpURL); err != nil {
			return err
		}
	}
	c := BuildConfig(recs, defs, notes)
	if !*asJSON {
		_, err := io.WriteString(stdout, c.Markdown())
		return err
	}
	out, err := json.MarshalIndent(c, "", " ")
	if err != nil {
		return err
	}
	_, err = stdout.Write(append(out, '\n'))
	return err
}
