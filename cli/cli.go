// Package cli is ahto's command line: the root command, its global flags and
// the wiring that loads the settings and sets up the logger before any command
// runs. Add a command by appending to Commands in New.
//
// A service with its own settings type builds its command line from the same
// parts: Flags, Before and ConfigCommand.
package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"
	"golang.org/x/term"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/logger"
	"github.com/inorbithr/ahto/src/perf"
	"github.com/inorbithr/ahto/src/protocol/clientidem"
	"github.com/inorbithr/ahto/src/ui"
)

// EnvPrefix starts every environment variable ahto reads.
const EnvPrefix = "AHTO_"

// Run builds the root command and runs it with args (os.Args).
func Run(ctx context.Context, args []string, version string) error {
	return New(version).Run(ctx, args)
}

// New returns the root command.
func New(version string) *ucli.Command {
	o := Options{EnvPrefix: EnvPrefix}
	wrapHelp()
	return keepCommas(&ucli.Command{
		Name:        "ahto",
		Usage:       "a code intelligence engine that runs on your machine",
		Description: description,
		Version:     version,
		Flags:       Flags(o),
		Before:      Before[Settings](o),
		After:       After,
		// The library asks the root for every command below it.
		ExitErrHandler: exitOnlyWhenAsked,
		// Help lists the groups in the order their first command appears here, and the
		// commands of a group in this order: the first steps first, then by workflow.
		Commands: []*ucli.Command{
			// Start here
			SetupCommand(), CrawlCommand(), ServeCommand(), QueryServiceCommand(),
			// Ask the lake
			FunctionCommand(), QueryCommand(), FilesCommand(), HistoryCommand(), InspectCommand(), CatCommand(), ShowCommand(), SearchCommand(),
			SecurityCommand(), DepsCommand(),
			// Look after the lake
			RepoCommand(), LoginCommand(), ParseCommand(), StorageCommand(),
			// Gateway
			MCPToolsCommand(), WriteTokenCommand(), DebugTokenCommand(), UICommand(), IdentityCommand(), NodeCommand(), MigrateCommand(), MCPHeadersCommand(), MCPProxyCommand(), MonitorCommand(),
			// Agents and peers
			AgentCommand(), TaskCommand(), DecideCommand(), AskCommand(), P2PCommand(),
			// Look after ahto
			DoctorCommand(), InstallCheckCommand(), SelfReviewCommand(), VersionCommand(), ConfigCommand[Settings](), UpgradeCommand(), ReleaseCommand(),
			// Tools
			CheckCommand(), CasCommand(), BundleCommand(), BenchCommand(), SandboxCommand(),
		},
	})
}

// exitOnlyWhenAsked ends the process for an exit the command itself returned (ucli.Exit) and
// leaves every other error to the caller of Run. Left alone, the library also looks inside a
// wrapped error, finds the exit code of a failed child process such as git, and ends the
// process with that code before main can print the error (atlas/studies/0144).
func exitOnlyWhenAsked(_ context.Context, _ *ucli.Command, err error) {
	switch err.(type) { //nolint:errorlint // only the error itself counts, not what it wraps
	case ucli.ExitCoder, ucli.MultiError:
		ucli.HandleExitCoder(err)
	}
}

// keepCommas makes every slice flag in the tree take one value per use, so a label, a
// criterion or evidence may hold a comma; each slice flag says "repeat for more".
// urfave/cli reads the setting from the command that owns the flag, not from the root.
func keepCommas(c *ucli.Command) *ucli.Command {
	c.DisableSliceFlagSeparator = true
	for _, s := range c.Commands {
		keepCommas(s)
	}
	return c
}

// description is the root command's help text. Explicit newlines keep their
// indent in urfave/cli's wrap.
const description = `ahto copies a repository's whole history to your disk as tables you can
query with SQL, parses the code into symbols, imports and calls, and matches
its packages against security advisories. One local port serves all of it to
you, your programs and your coding agents.

First steps:
  ahto setup                                           connect your coding agents to ahto
  ahto crawl https://github.com/golang/example         copy a history to your disk and parse it
  ahto function call explain_symbol name=cleanListing  a symbol, its callers, tests and history
  ahto serve                                           the web app and every API on one port

Run ahto <command> --help for a command's options. More at https://ahto.dev.`

var wrapOnce sync.Once

// wrapHelp makes help text wrap at the terminal's width, at most 100 columns
// (100 when stdout is not a terminal). Flags are aligned in a column first and
// wrapped after, each under its own usage column. A repeatable flag drops
// urfave/cli's "[ --name ]" hint, which widens the column for every flag; its
// usage says "repeat".
func wrapHelp() {
	wrapOnce.Do(func() {
		flagString := ucli.FlagStringer
		ucli.FlagStringer = func(f ucli.Flag) string {
			name, usage, ok := strings.Cut(flagString(f), "\t")
			if i := strings.Index(name, " [ -"); ok && i > 0 {
				name = name[:i]
			}
			if !ok {
				return name
			}
			return name + "\t" + usage
		}
		ucli.HelpPrinter = func(w io.Writer, templ string, data any) {
			width := helpWidth()
			var b strings.Builder
			ucli.HelpPrinterCustom(&b, strings.ReplaceAll(templ, categoriesRef, categoriesInOrder), data, map[string]any{
				"wrap":   func(s string, offset int) string { return wrapText(s, offset, offset, width) },
				"groups": groups,
			})
			_, _ = io.WriteString(w, wrapFlags(b.String(), width))
		}
	})
}

// urfave/cli sorts command groups by name. ahto lists them in the order their
// first command has in Commands, so help reads by workflow and setup comes
// first: categoriesInOrder is urfave's category template ranging over groups
// instead of VisibleCategories.
const (
	categoriesRef     = `{{template "visibleCommandCategoryTemplate" .}}`
	categoriesInOrder = `{{range groups .}}{{if .Name}}

   {{.Name}}:{{range .VisibleCommands}}
     {{join .Names ", "}}{{"\t"}}{{.Usage}}{{end}}{{else}}{{template "visibleCommandTemplate" .}}{{end}}{{end}}`
)

// groups returns cmd's visible command groups, the unnamed one first and the
// others in the order their first command has in cmd.Commands.
func groups(cmd *ucli.Command) []ucli.CommandCategory {
	cats := cmd.VisibleCategories()
	first := map[string]int{}
	for i, c := range cmd.Commands {
		if _, ok := first[c.Category]; !ok {
			first[c.Category] = i
		}
	}
	slices.SortStableFunc(cats, func(a, b ucli.CommandCategory) int {
		switch {
		case a.Name() == "":
			return -1
		case b.Name() == "":
			return 1
		}
		return cmp.Compare(first[a.Name()], first[b.Name()])
	})
	return cats
}

// wrapText breaks each line of s at spaces so it fits in width columns, the
// first line starting at column first and the others indented by offset. An
// indented line (an example command) is left whole, as is a flag line, which
// still has its tab.
func wrapText(s string, first, offset, width int) string {
	pad := strings.Repeat(" ", offset)
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if strings.Contains(line, "\t") || strings.HasPrefix(line, " ") {
			continue
		}
		var b strings.Builder
		col, n := first, 0
		for _, word := range strings.Fields(line) {
			switch {
			case n > 0 && col+1+len(word) > width:
				b.WriteString("\n" + pad)
				col = offset
			case n > 0:
				b.WriteByte(' ')
				col++
			}
			b.WriteString(word)
			col += len(word)
			n++
		}
		lines[i] = b.String()
	}
	return strings.Join(lines, "\n"+pad)
}

// wrapFlags wraps each rendered flag line ("   --name type   usage") wider than
// width, its usage under its usage column. A flag whose column leaves less than
// 30 columns is left as it is.
func wrapFlags(out string, width int) string {
	lines := strings.Split(out, "\n")
	for i, line := range lines {
		rest := strings.TrimLeft(line, " ")
		if len(line) <= width || !strings.HasPrefix(rest, "-") {
			continue
		}
		gap := strings.Index(rest, "  ")
		if gap < 0 {
			continue
		}
		col := len(line) - len(strings.TrimLeft(rest[gap:], " "))
		if col > width-30 {
			continue
		}
		lines[i] = line[:col] + wrapText(line[col:], col, col, width)
	}
	return strings.Join(lines, "\n")
}

func helpWidth() int {
	w, _, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil || w <= 0 || w > 100 {
		return 100
	}
	return max(w, 60)
}

// Options describes how a program loads its settings.
type Options struct {
	// EnvPrefix starts every environment variable read, for example "AHTO_".
	EnvPrefix string
	// Paths are config files or directories read on every run, in order,
	// before the ones given with --config. A directory is read as
	// config.Dir: base.yaml, <environment>.yaml, local.yaml.
	Paths []string
	// Sources, when set, returns sources applied last, after the global
	// flags: a service's own flags, a secret store.
	Sources func(cmd *ucli.Command) []config.Source
}

// logLevelAsked reports whether the person chose the log level: with --log-level or the
// <prefix>LOG_LEVEL variable, or a file that sets a level other than the environment's
// default.
func logLevelAsked(cmd *ucli.Command, prefix string, base config.Config) bool {
	return cmd.IsSet("log-level") || os.Getenv(prefix+"LOG_LEVEL") != "" || base.Log.Level != config.Default(base.Env).Log.Level
}

// Flags returns the global flags Before reads.
func Flags(o Options) []ucli.Flag {
	p := o.EnvPrefix
	return []ucli.Flag{
		&ucli.StringFlag{Name: "env", Aliases: []string{"e"}, Usage: "development, test, staging or production; default development (or " + p + "ENV)"},
		&ucli.StringSliceFlag{Name: "config", Aliases: []string{"c"}, Usage: "a YAML file, or a directory of base.yaml and <environment>.yaml; repeat to layer (or " + p + "CONFIG)"},
		&ucli.StringFlag{Name: "log-level", Usage: "trace, debug, info, warn, error, fatal, panic or disabled (or " + p + "LOG_LEVEL)"},
		&ucli.StringFlag{Name: "log-format", Usage: "console or json (or " + p + "LOG_FORMAT)"},
		&ucli.StringFlag{Name: "progress", Sources: ucli.EnvVars(p + "PROGRESS"), Usage: "how progress shows on stderr: auto (live on a terminal, lines elsewhere), plain, or json (one event per line)"},
		&ucli.StringFlag{Name: "lake", Usage: "the lake directory, lake.dir (or " + p + "LAKE_DIR)"},
		&ucli.StringFlag{Name: "profile", Sources: ucli.EnvVars(p + "PROFILE"), Usage: "write Go profiles (cpu, heap, mutex and more) to this directory; add \",report\" for a table of spans and \",trace\" for an execution trace, or give \"report\" alone"},
		&ucli.StringFlag{Name: idemFlag, Sources: ucli.EnvVars(p + "IDEMPOTENCY_KEY"), Usage: "the Idempotency-Key a write to the gateway carries, so a script can send it again after a restart and have it applied once (1 to 255 printable ASCII); without it each write call makes its own"},
		&ucli.StringFlag{Name: "pprof-listen", Sources: ucli.EnvVars(p + "PPROF_LISTEN"), Usage: "serve Go's pprof on this loopback address, for example 127.0.0.1:6060"},
	}
}

// Before returns the hook that runs before every command: it loads the
// settings of type T, installs the logger and puts the settings into the
// context (as T and as the base config.Config). T is config.Config or a
// struct that embeds it inline.
//
// Settings are resolved in this order, later wins: T's defaults for the
// environment, o.Paths, --config paths, the saved file (SavedFile), variables,
// global flags, o.Sources.
//
// The context also holds a Reload[T] that loads the settings again from the same
// places, for a server told to reload (SIGHUP).
func Before[T any](o Options) ucli.BeforeFunc {
	return func(ctx context.Context, cmd *ucli.Command) (context.Context, error) {
		// `config` only prints: its load leaves out the checks of host state (a key file in
		// the service user's data dir). Reload and every other command keep them.
		lctx := ctx
		if cmd.Args().First() == "config" {
			lctx = context.WithValue(ctx, printOnlyKey{}, true)
		}
		cfg, paths, err := load[T](lctx, cmd, o)
		if err != nil {
			return ctx, err
		}
		b, ok := any(&cfg).(interface{ Base() *config.Config })
		if !ok {
			return ctx, fmt.Errorf("cli: settings type %T does not embed config.Config", cfg)
		}
		base := *b.Base()
		// A key the gateway would refuse stops the command before any call.
		if err := checkIdemKey(cmd.String(idemFlag)); err != nil {
			return ctx, err
		}
		// Logs go through the renderer, so a live progress line (crawl) is cleared
		// before a log line and drawn again after it.
		if _, ok := cmd.Root().ErrWriter.(*ui.Renderer); !ok {
			mode, err := ui.ParseMode(cmd.String("progress"))
			if err != nil {
				return ctx, err
			}
			cmd.Root().ErrWriter = ui.New(cmd.Root().ErrWriter, ui.Options{Mode: mode})
		}
		if err := logger.Setup(logger.Options{Level: base.Log.Level, Format: base.Log.Format, Output: cmd.Root().ErrWriter}); err != nil {
			return ctx, err
		}
		// The line is for someone who asked for debug: with the development default level
		// it would head the output of every command, and clutter what a script parses.
		if logLevelAsked(cmd, o.EnvPrefix, base) {
			log.Debug().Str("env", string(base.Env)).Strs("config_paths", paths).Msg("config loaded")
		}
		reload := Reload[T](func(ctx context.Context) (T, error) {
			cfg, _, err := load[T](ctx, cmd, o)
			return cfg, err
		})
		ctx = config.WithContext(ctx, reload)
		ctx = config.WithContext(ctx, Tracer{
			SavedFile: SavedFile(o.EnvPrefix, base.Env),
			Trace: func(ctx context.Context, candidate []byte, extra ...config.Source) ([]config.Traced, error) {
				env, sources, _, err := layers(cmd, o, candidate)
				if err != nil {
					return nil, err
				}
				_, traced, err := config.Trace[T](ctx, env, append(sources, extra...)...)
				return traced, err
			},
		})
		ctx = config.WithContext(config.WithContext(ctx, base), cfg)
		notes := &clientidem.Notes{Key: cmd.String(idemFlag), Stderr: cmd.Root().ErrWriter}
		if cmd.Root().Metadata == nil {
			cmd.Root().Metadata = map[string]any{}
		}
		cmd.Root().Metadata[notesMeta] = notes
		ctx = clientidem.WithNotes(ctx, notes)
		p, ok := any(&cfg).(interface{ PublicMode() bool })
		return startPerf(ctx, cmd, ok && p.PublicMode())
	}
}

// perfKey holds the running perf.Session in the root command's Metadata, where After
// finds it.
const perfKey = "ahto.perf"

// startPerf starts the perf session --profile and --pprof-listen ask for. It runs last
// in Before, so nothing after it can fail and leave the session running. In public mode
// --pprof-listen is refused: pprof has no sign-in, and a public gateway is reached by
// people other than the owner.
func startPerf(ctx context.Context, cmd *ucli.Command, public bool) (context.Context, error) {
	root := cmd.Root()
	o := perf.Parse(root.String("profile"), root.ErrWriter)
	o.Listen = root.String("pprof-listen")
	if public && o.Listen != "" {
		return ctx, errors.New("--pprof-listen is off in public mode: pprof has no sign-in")
	}
	ctx, s, err := perf.Start(ctx, o)
	if err != nil {
		return ctx, err
	}
	if a := s.Addr(); a != "" {
		log.Info().Str("addr", "http://"+a+"/debug/pprof/").Msg("pprof listening")
	}
	if root.Metadata == nil {
		root.Metadata = map[string]any{}
	}
	root.Metadata[perfKey] = s
	return ctx, nil
}

// After stops the perf session Before started, writing its profiles and report. It runs
// also when the command failed.
func After(_ context.Context, cmd *ucli.Command) error {
	if s, ok := cmd.Root().Metadata[perfKey].(*perf.Session); ok {
		delete(cmd.Root().Metadata, perfKey)
		return s.Stop()
	}
	return nil
}

// Reload loads the settings again from the files, variables and flags Before read.
type Reload[T any] func(ctx context.Context) (T, error)

// load resolves the settings of type T and returns the config paths it read.
func load[T any](ctx context.Context, cmd *ucli.Command, o Options) (T, []string, error) {
	var zero T
	env, sources, paths, err := layers(cmd, o, nil)
	if err != nil {
		return zero, nil, err
	}
	cfg, err := config.Load[T](ctx, env, sources...)
	// Before anything starts a program, also at a reload.
	if w, ok := any(cfg).(interface{ WithholdSecrets() }); ok && err == nil {
		w.WithholdSecrets()
	}
	return cfg, paths, err
}

// Tracer loads the settings again from the same places Before read them and says, for
// each, where it came from (the settings service, src/settings).
type Tracer struct {
	// SavedFile is the saved settings file; empty when there is none.
	SavedFile string
	// Trace loads them. A non-nil candidate is read as the saved file's text; extra are
	// sources applied last, such as a command's own flags.
	Trace func(ctx context.Context, candidate []byte, extra ...config.Source) ([]config.Traced, error)
}

// layers lists the sources of the settings, in order, later wins: o.Paths, --config
// paths, the saved file, variables, global flags, o.Sources. A non-nil candidate is
// read as the saved file's text instead of the file.
func layers(cmd *ucli.Command, o Options, candidate []byte) (config.Environment, []config.Source, []string, error) {
	env, err := config.EnvironmentFrom(o.EnvPrefix, nil)
	if cmd.IsSet("env") {
		env, err = config.ParseEnvironment(cmd.String("env"))
	}
	if err != nil {
		return env, nil, nil, err
	}

	paths := append([]string{}, o.Paths...)
	if given := cmd.StringSlice("config"); len(given) > 0 {
		paths = append(paths, given...)
	} else {
		paths = append(paths, filepath.SplitList(os.Getenv(o.EnvPrefix+"CONFIG"))...)
	}
	var sources []config.Source
	for _, p := range paths {
		sources = append(sources, config.Path(p))
	}
	saved := SavedFile(o.EnvPrefix, env)
	if candidate != nil {
		sources = append(sources, config.TextSource(saved, candidate))
	} else {
		sources = append(sources, config.Optional(saved))
	}
	flags := map[string]any{}
	for flag, key := range map[string]string{"log-level": "log.level", "log-format": "log.format", "lake": "lake.dir"} {
		if cmd.IsSet(flag) {
			flags[key] = cmd.String(flag)
		}
	}
	sources = append(sources, config.Env(o.EnvPrefix, nil), config.Values("flags", flags))
	if o.Sources != nil {
		sources = append(sources, o.Sources(cmd)...)
	}
	return env, sources, paths, nil
}

// SavedFile is the file the settings service saves to: <prefix>SETTINGS_FILE when set,
// else settings.yaml in the program's folder of the user config directory
// (~/.config/ahto/settings.yaml). The test environment has none unless the variable
// names one, so a test never reads a person's saved settings.
func SavedFile(prefix string, env config.Environment) string {
	if p := os.Getenv(prefix + "SETTINGS_FILE"); p != "" {
		return p
	}
	if env == config.Test {
		return ""
	}
	dir := identity.ConfigHome()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, strings.ToLower(strings.TrimSuffix(prefix, "_")), "settings.yaml")
}

// ConfigCommand returns the "config" command, which prints the settings of
// type T in effect as YAML.
func ConfigCommand[T any]() *ucli.Command {
	return &ucli.Command{
		Name:     "config",
		Usage:    "print the settings in effect as YAML",
		Category: "Look after ahto",
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			cfg, _ := config.FromContext[T](ctx)
			out, err := config.Marshal(cfg)
			if err != nil {
				return err
			}
			_, err = cmd.Root().Writer.Write(out)
			return err
		},
	}
}
