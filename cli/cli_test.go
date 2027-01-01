package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"
	"go.yaml.in/yaml/v4"

	"github.com/inorbithr/ahto/src/config"
)

// run executes the command line and returns the config it printed, the log
// output and the error.
func run(t *testing.T, args ...string) (config.Config, string, error) {
	t.Helper()
	oldLog, oldCtx := log.Logger, zerolog.DefaultContextLogger
	t.Cleanup(func() { log.Logger, zerolog.DefaultContextLogger = oldLog, oldCtx })

	var out, errOut bytes.Buffer
	cmd := New("test")
	cmd.Writer, cmd.ErrWriter = &out, &errOut
	err := cmd.Run(t.Context(), append([]string{"ahto"}, args...))
	var cfg Settings
	if err == nil && out.Len() > 0 {
		if yerr := yaml.Load(out.Bytes(), &cfg, yaml.WithKnownFields()); yerr != nil {
			t.Fatalf("output is not a config: %q", out.String())
		}
	}
	return cfg.Config, errOut.String(), err
}

func TestSettingsOrder(t *testing.T) {
	for _, k := range []string{"ENV", "CONFIG", "LOG_LEVEL", "LOG_FORMAT"} {
		t.Setenv(EnvPrefix+k, "")
	}

	cfg, _, err := run(t, "config")
	if err != nil || cfg != config.Default(config.Development) {
		t.Fatalf("defaults: %+v, %v", cfg, err)
	}

	// File < environment variable < flag.
	path := filepath.Join(t.TempDir(), "prod.yaml")
	if err := os.WriteFile(path, []byte("log:\n  level: warn\n  format: console\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvPrefix+"ENV", "production")
	t.Setenv(EnvPrefix+"CONFIG", path)
	t.Setenv(EnvPrefix+"LOG_FORMAT", "json")
	cfg, _, err = run(t, "--log-level", "debug", "config")
	want := config.Config{Env: config.Production, Log: config.Log{Level: "debug", Format: "json"}}
	if err != nil || cfg != want {
		t.Fatalf("layers: %+v, %v, want %+v", cfg, err, want)
	}

	// --env wins over AHTO_ENV, and the logger is live at the chosen level.
	t.Setenv(EnvPrefix+"CONFIG", "")
	cfg, logs, err := run(t, "--env", "staging", "--log-level", "debug", "config")
	if err != nil || cfg.Env != config.Staging || !strings.Contains(logs, `"message":"config loaded"`) {
		t.Fatalf("env flag: %+v, logs %q, %v", cfg, logs, err)
	}
}

// The "config loaded" line is for someone who asked for debug: the development default
// level shows no DBG line, so a script that parses a command's output sees none (issue 1122).
func TestConfigLoadedLineOnlyWhenAsked(t *testing.T) {
	for _, k := range []string{"ENV", "CONFIG", "LOG_LEVEL", "LOG_FORMAT"} {
		t.Setenv(EnvPrefix+k, "")
	}
	if _, logs, err := run(t, "config"); err != nil || strings.Contains(logs, "config loaded") {
		t.Fatalf("default level: logs %q, %v", logs, err)
	}
	if _, logs, err := run(t, "--log-level", "debug", "config"); err != nil || !strings.Contains(logs, "config loaded") {
		t.Fatalf("--log-level debug: logs %q, %v", logs, err)
	}
	t.Setenv(EnvPrefix+"LOG_LEVEL", "debug")
	if _, logs, err := run(t, "config"); err != nil || !strings.Contains(logs, "config loaded") {
		t.Fatalf("%sLOG_LEVEL=debug: logs %q, %v", EnvPrefix, logs, err)
	}
}

func TestBadSettingsStopTheCommand(t *testing.T) {
	for _, k := range []string{"ENV", "CONFIG", "LOG_LEVEL", "LOG_FORMAT"} {
		t.Setenv(EnvPrefix+k, "")
	}
	for _, args := range [][]string{
		{"--env", "moon", "config"},
		{"--log-level", "loud", "config"},
		{"--config", filepath.Join(t.TempDir(), "none.yaml"), "config"},
	} {
		if cfg, _, err := run(t, args...); err == nil {
			t.Errorf("%v: accepted, printed %+v", args, cfg)
		}
	}
}

// Only an exit a command asked for (ucli.Exit) ends the process inside the library. A failed
// child process has an exit code too; wrapped in an error of ours it comes back from Run, so
// main prints it as "ahto: ..." and picks the exit code.
func TestOnlyOurExitsEndTheProcess(t *testing.T) {
	for _, k := range []string{"ENV", "CONFIG", "LOG_LEVEL", "LOG_FORMAT"} {
		t.Setenv(EnvPrefix+k, "")
	}
	child := exec.CommandContext(t.Context(), os.Args[0], "-no-such-flag").Run()
	if _, ok := errors.AsType[*exec.ExitError](child); !ok {
		t.Fatalf("the child did not fail with an exit code: %v", child)
	}
	exiter, errWriter := ucli.OsExiter, ucli.ErrWriter
	t.Cleanup(func() { ucli.OsExiter, ucli.ErrWriter = exiter, errWriter })
	for name, c := range map[string]struct {
		err    error
		code   int // -1: the library must not exit
		stderr string
	}{
		"a wrapped child failure": {fmt.Errorf("read the commit: %w", child), -1, ""},
		"a plain error":           {errors.New("no such repository"), -1, ""},
		"an exit we asked for":    {ucli.Exit("two tests failed", 3), 3, "two tests failed\n"},
		"a silent exit":           {ucli.Exit("", 4), 4, ""},
	} {
		code, printed := -1, bytes.Buffer{}
		ucli.OsExiter, ucli.ErrWriter = func(n int) { code = n }, &printed
		cmd := New("test")
		cmd.Writer, cmd.ErrWriter = io.Discard, io.Discard
		cmd.Commands = append(cmd.Commands, &ucli.Command{
			Name: "group",
			Commands: []*ucli.Command{{
				Name:   "fail",
				Action: func(context.Context, *ucli.Command) error { return c.err },
			}},
		})
		err := cmd.Run(t.Context(), []string{"ahto", "group", "fail"})
		if !errors.Is(err, c.err) || code != c.code || printed.String() != c.stderr {
			t.Errorf("%s: returned %v, exit code %d, printed %q", name, err, code, printed.String())
		}
	}
}

// settingsA is a service's settings: the base plus its own section.
type settingsA struct {
	config.Config `yaml:",inline"`
	HTTP          struct {
		Addr string `yaml:"addr"`
	} `yaml:"http"`
}

func (c *settingsA) SetDefaults(env config.Environment) {
	c.Config.SetDefaults(env)
	c.HTTP.Addr = "127.0.0.1:8080"
}

// A service reuses Flags, Before and ConfigCommand with its own type, its own
// config directory and its own flag.
func TestServiceCommandLine(t *testing.T) {
	for _, k := range []string{"ENV", "CONFIG", "LOG_LEVEL", "LOG_FORMAT", "HTTP_ADDR"} {
		t.Setenv(EnvPrefix+k, "")
	}
	oldLog, oldCtx := log.Logger, zerolog.DefaultContextLogger
	t.Cleanup(func() { log.Logger, zerolog.DefaultContextLogger = oldLog, oldCtx })

	shared, own := t.TempDir(), t.TempDir()
	for path, body := range map[string]string{
		filepath.Join(shared, "base.yaml"):    "log:\n  level: warn\n",
		filepath.Join(own, "base.yaml"):       "http:\n  addr: 0.0.0.0:9000\n",
		filepath.Join(own, "staging.yaml"):    "log:\n  format: console\nhttp:\n  addr: 0.0.0.0:9001\n",
		filepath.Join(own, "production.yaml"): "http:\n  addr: 0.0.0.0:443\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	o := Options{EnvPrefix: EnvPrefix, Paths: []string{shared, own}, Sources: func(cmd *ucli.Command) []config.Source {
		values := map[string]any{}
		if cmd.IsSet("addr") {
			values["http.addr"] = cmd.String("addr")
		}
		return []config.Source{config.Values("service flags", values)}
	}}
	run := func(args ...string) settingsA {
		t.Helper()
		var out, errOut bytes.Buffer
		cmd := &ucli.Command{
			Name:     "service-a",
			Flags:    append(Flags(o), &ucli.StringFlag{Name: "addr"}),
			Before:   Before[settingsA](o),
			Commands: []*ucli.Command{ConfigCommand[settingsA]()},
			Writer:   &out, ErrWriter: &errOut,
		}
		if err := cmd.Run(t.Context(), append([]string{"service-a"}, args...)); err != nil {
			t.Fatal(err)
		}
		var cfg settingsA
		if err := yaml.Load(out.Bytes(), &cfg, yaml.WithKnownFields()); err != nil {
			t.Fatalf("output is not the service settings: %q", out.String())
		}
		return cfg
	}

	if got := run("--env", "staging", "config"); got.HTTP.Addr != "0.0.0.0:9001" || got.Log != (config.Log{Level: "warn", Format: "console"}) {
		t.Errorf("staging: %+v", got)
	}
	if got := run("--env", "production", "config"); got.HTTP.Addr != "0.0.0.0:443" || got.Log != (config.Log{Level: "warn", Format: "json"}) {
		t.Errorf("production: %+v", got)
	}
	t.Setenv(EnvPrefix+"HTTP_ADDR", "0.0.0.0:7000")
	if got := run("config"); got.HTTP.Addr != "0.0.0.0:7000" {
		t.Errorf("variable: %+v", got)
	}
	if got := run("--addr", ":1", "config"); got.HTTP.Addr != ":1" {
		t.Errorf("flag: %+v", got)
	}
}

func TestProtocolSection(t *testing.T) {
	for _, k := range []string{"ENV", "CONFIG", "LOG_LEVEL", "LOG_FORMAT"} {
		t.Setenv(EnvPrefix+k, "")
	}
	write := func(body string) string {
		path := filepath.Join(t.TempDir(), "ahto.yaml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	// mcp-tools prints the tool table without serving it; a denied tool is not in it.
	var out bytes.Buffer
	cmd := New("test")
	cmd.Writer, cmd.ErrWriter = &out, &bytes.Buffer{}
	path := write("protocol:\n  listen: 127.0.0.1:9\n  mcp:\n    deny: [base_watch]\n    tools:\n      base_ping:\n        title: Ping\n")
	if err := cmd.Run(t.Context(), []string{"ahto", "--config", path, "--log-level", "error", "mcp-tools"}); err != nil {
		t.Fatal(err)
	}
	var table struct {
		Server struct{ Name, Version string }
		Tools  []struct{ Name, Title string }
	}
	if err := json.Unmarshal(out.Bytes(), &table); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	// Every tool has a title from its name ("Source: get blame"); the config's wins.
	var names []string
	titles := map[string]string{}
	for _, tool := range table.Tools {
		names = append(names, tool.Name)
		titles[tool.Name] = tool.Title
	}
	if got := strings.Join(names, ","); table.Server.Name != "ahto" || table.Server.Version != "test" || titles["base_ping"] != "Ping" || titles["source_get_blame"] != "Source: get blame" || got != "agent_ask,agent_cancel_dispatch,agent_cancel_run,agent_dispatch,agent_get_run,agent_list_agents,agent_list_run_events,agent_list_runs,agent_run,agent_test_mcp_server,agent_watch_run,artifact_add_comment,artifact_add_version,artifact_approve_version,artifact_cosign_version,artifact_create_artifact,artifact_get_artifact,artifact_get_blob,artifact_list_artifact_ops,artifact_list_artifacts,artifact_list_comments,artifact_list_versions,artifact_put_blob,artifact_remove_artifact,artifact_resolve_comment,artifact_retitle_artifact,artifact_set_artifact_private,artifact_set_artifact_role,artifact_set_migrate_floor,artifact_watch_artifacts,base_check_update,base_get_info,base_get_sandbox,base_list_services,base_ping,base_watch_status,"+
		"debug_create_probe,debug_find_traces,debug_get_crash,debug_get_node_stats,debug_get_probe_sites,debug_get_trace,debug_list_crashes,debug_list_logs,debug_list_probes,debug_list_targets,debug_remove_probe,debug_report_crash,"+
		"decide_decide,decide_record_outcome,"+
		"deps_list_outdated,deps_sync_versions,"+
		"function_add,function_call,function_get,function_get_run,function_list,function_list_runs,function_remove,function_test,function_watch_runs,"+
		"monitor_add_monitor,monitor_get_monitor,monitor_get_series,monitor_get_summary,monitor_list_monitors,monitor_list_runs,monitor_remove_monitor,monitor_run_once,monitor_test_monitor,monitor_update_monitor,monitor_watch_monitors,"+
		"p2p_admit_member,p2p_announce_join,p2p_create_invite,p2p_create_network,p2p_decline_join_request,p2p_finish_join,p2p_get_join_status,p2p_get_member_at,p2p_get_self,p2p_join_network,p2p_leave_network,p2p_list_join_requests,p2p_list_members,p2p_list_networks,p2p_list_peers,p2p_publish_log,p2p_revoke_invite,p2p_revoke_member,p2p_set_network_bootstrap,p2p_watch_join_requests,p2p_watch_peers,"+
		"security_get_advisory,security_get_posture,security_get_sources,security_list_dependencies,security_list_findings,security_search_advisories,security_stream_findings,security_sync_advisories,"+
		"settings_list_settings,settings_restart_gateway,settings_update_settings,"+
		"source_add_repository,source_find_files,source_get_activity,source_get_blame,source_get_commit,source_get_file,source_get_file_summary,source_get_pulls,source_get_review,source_get_schema,source_get_sync_job,source_get_syntax,source_get_tree,source_get_upkeep,"+
		"source_list_authors,source_list_file_stats,source_list_folders,source_list_history,source_list_refs,source_list_repositories,source_list_sync_jobs,source_remove_repository,source_resolve,source_run_query,"+
		"source_search,source_set_sync_schedule,source_stream_activity,source_stream_file_stats,source_stream_history,source_stream_query,source_stream_time_lapse,source_stream_upkeep,source_sync_repository,source_watch_pulls,source_watch_snapshots,source_watch_sync_jobs,"+
		"task_add_comment,task_add_link,task_add_task,task_claim_role,task_create_task_issue,task_export,task_forget_role_notes,task_get_chain,task_get_role,task_get_task,task_get_tree,task_import,task_list_history,task_list_late,task_list_next,task_list_tasks,task_move_task,task_note_role,task_plan_tasks,task_release_role,task_remove_link,task_remove_task,task_set_state,task_sync_issues,task_take_over_role,task_update_task,task_watch_tasks" {
		t.Errorf("table: %+v, tools %s, titles %v", table.Server, got, titles)
	}

	// A gateway that would listen beyond this machine does not start, a member of an
	// authority (identity on) included: allow_remote is the one switch that opens it.
	for name, body := range map[string]string{
		"plain":  "protocol:\n  listen: 0.0.0.0:8080\n",
		"member": "protocol:\n  listen: 0.0.0.0:8080\np2p:\n  enabled: true\n  networks:\n    - id: acme\n      authority: {member: true}\n",
	} {
		if _, _, err := run(t, "--config", write(body), "serve"); err == nil || !strings.Contains(err.Error(), "allow_remote") {
			t.Errorf("%s remote listen: %v", name, err)
		}
	}
	if _, _, err := run(t, "--config", write("protocol:\n  nope: 1\n"), "config"); err == nil {
		t.Error("an unknown protocol key passed")
	}
}

// ahto serve --stdio speaks MCP on the command's reader and writer, one message per
// line and nothing else on the writer, and stops when the reader closes. It binds no
// port, so a config that listens beyond this machine still starts it.
func TestServeStdio(t *testing.T) {
	for _, k := range []string{"ENV", "CONFIG", "LOG_LEVEL", "LOG_FORMAT"} {
		t.Setenv(EnvPrefix+k, "")
	}
	path := filepath.Join(t.TempDir(), "ahto.yaml")
	body := "lake:\n  dir: " + filepath.Join(t.TempDir(), "lake") + "\nprotocol:\n  listen: 0.0.0.0:9\n  allow_remote: true\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	cmd := New("test")
	cmd.Reader, cmd.Writer, cmd.ErrWriter = inR, outW, &bytes.Buffer{}
	done := make(chan error, 1)
	go func() {
		done <- cmd.Run(t.Context(), []string{"ahto", "--config", path, "--log-level", "error", "serve", "--stdio"})
		_ = inR.Close()
		_ = outW.Close()
	}()
	// Write and read at once, and read to the end, so a command that does something else
	// (prints help, say) fails the test instead of hanging it.
	go func() {
		_, _ = io.WriteString(inW, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`+"\n")
	}()
	out := bufio.NewReader(outR)
	line, err := out.ReadBytes('\n')
	go func() { _, _ = io.Copy(io.Discard, out) }()
	if err != nil {
		t.Fatalf("%v: %s", err, line)
	}
	var res struct {
		ID     int
		Result struct {
			ServerInfo struct{ Name, Version string }
		}
	}
	if err := json.Unmarshal(line, &res); err != nil || res.ID != 1 || res.Result.ServerInfo.Name != "ahto" || res.Result.ServerInfo.Version != "test" {
		t.Errorf("initialize: %v: %s", err, line)
	}
	_ = inW.Close()
	if err := <-done; err != nil {
		t.Errorf("serve --stdio: %v", err)
	}
}

// ahto migrate runs the embedded migrations of every adapter in the config, skips
// a kind with none, rolls back one adapter, and writes the next migration file.
func TestMigrateCommand(t *testing.T) {
	for _, k := range []string{"ENV", "CONFIG", "LOG_LEVEL", "LOG_FORMAT"} {
		t.Setenv(EnvPrefix+k, "")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "ahto.yaml")
	body := "adapters:\n  local:\n    kind: duckdb\n    path: " + filepath.Join(dir, "local.duckdb") + "\n  lake:\n    kind: parquet\n    dir: " + dir + "\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	migrate := func(args ...string) (string, error) {
		var out bytes.Buffer
		cmd := New("test")
		cmd.Writer, cmd.ErrWriter = &out, &bytes.Buffer{}
		err := cmd.Run(t.Context(), append([]string{"ahto", "--config", path, "--log-level", "error", "migrate"}, args...))
		return out.String(), err
	}
	for _, step := range []struct {
		args []string
		want []string
	}{
		{[]string{"status"}, []string{"ADAPTER KIND MIGRATION", "lake parquet - no migrations", "local duckdb 00001_schema_info.sql pending"}},
		{[]string{"up"}, []string{"lake (parquet): no migrations", "local (duckdb): applied 00001_schema_info.sql", "local (duckdb): applied 00002_tasks.sql", "local (duckdb): applied 00003_debug.sql", "local (duckdb): applied 00004_runs.sql", "local (duckdb): applied 00005_debug_probes.sql", "local (duckdb): applied 00006_run_patches.sql", "local (duckdb): applied 00007_run_usage.sql", "local (duckdb): applied 00008_decisions.sql", "local (duckdb): applied 00009_decision_outcomes.sql", "local (duckdb): applied 00010_record_probes.sql", "local (duckdb): applied 00011_run_tool_calls.sql", "local (duckdb): applied 00012_debug_sites.sql", "local (duckdb): applied 00013_run_started_by.sql", "local (duckdb): applied 00014_task_issue.sql", "local (duckdb): applied 00015_task_issue_intent.sql", "local (duckdb): applied 00016_run_kept_output.sql", "local (duckdb): applied 00017_request_records.sql", "local (duckdb): applied 00018_run_cancelled.sql", "local (duckdb): applied 00019_run_cost_known.sql", "local (duckdb): applied 00020_run_task_parent.sql", "local (duckdb): applied 00021_task_folders.sql", "local (duckdb): applied 00022_op_scope.sql", "local (duckdb): applied 00023_artifacts.sql", "local (duckdb): applied 00024_artifact_blob_files.sql", "local (duckdb): applied 00025_artifact_blobs_by_hash.sql", "local (duckdb): applied 00026_artifact_net_title.sql", "local (duckdb): applied 00027_task_form.sql", "local (duckdb): applied 00028_debug_build_commits.sql", "local (duckdb): applied 00029_history.sql"}},
		{[]string{"status", "local"}, []string{"local duckdb 00001_schema_info.sql applied"}},
		{[]string{"up", "local"}, []string{"local (duckdb): up to date at version 29"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00029_history.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00028_debug_build_commits.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00027_task_form.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00026_artifact_net_title.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00025_artifact_blobs_by_hash.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00024_artifact_blob_files.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00023_artifacts.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00022_op_scope.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00021_task_folders.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00020_run_task_parent.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00019_run_cost_known.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00018_run_cancelled.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00017_request_records.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00016_run_kept_output.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00015_task_issue_intent.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00014_task_issue.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00013_run_started_by.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00012_debug_sites.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00011_run_tool_calls.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00010_record_probes.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00009_decision_outcomes.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00008_decisions.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00007_run_usage.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00006_run_patches.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00005_debug_probes.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00004_runs.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00003_debug.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00002_tasks.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): rolled back 00001_schema_info.sql"}},
		{[]string{"down", "local"}, []string{"local (duckdb): nothing to roll back"}},
	} {
		out, err := migrate(step.args...)
		if err != nil {
			t.Fatalf("migrate %v: %v", step.args, err)
		}
		squeezed := strings.Join(strings.Fields(out), " ") // the width of a column is not what is tested
		for _, w := range step.want {
			if !strings.Contains(squeezed, w) {
				t.Errorf("migrate %v: %q not in\n%s", step.args, w, out)
			}
		}
	}
	if _, err := migrate("down"); err == nil {
		t.Error("migrate down with no adapter named passed")
	}
	if _, err := migrate("up", "nope"); err == nil || !strings.Contains(err.Error(), `"nope"`) {
		t.Errorf("an unknown adapter: %v", err)
	}

	// create numbers the next file after the last one of the kind, and a kind with
	// no transactions starts with NO TRANSACTION.
	src := t.TempDir()
	for _, kind := range []string{"duckdb", "clickhouse"} {
		if err := os.MkdirAll(filepath.Join(src, kind), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, kind, "00001_schema_info.sql"), []byte("-- +goose Up\n-- +goose Down\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := migrate("create", "--dir", src, kind, "add orders")
		want := filepath.Join(src, kind, "00002_add_orders.sql")
		if err != nil || !strings.Contains(out, "created "+want) {
			t.Fatalf("create %s: %q, %v", kind, out, err)
		}
		b, err := os.ReadFile(want) //nolint:gosec // a test file
		if err != nil || strings.Contains(string(b), "NO TRANSACTION") != (kind == "clickhouse") {
			t.Errorf("%s: %s, %v", want, b, err)
		}
	}
	if _, err := migrate("create", "--dir", src, "parquet", "x"); err == nil {
		t.Error("create for a kind with no migrations passed")
	}

	// An unknown key under migrations is an error, like everywhere else.
	if err := os.WriteFile(path, []byte(body+"    migrations:\n      nope: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := migrate("status"); err == nil {
		t.Error("an unknown migrations key passed")
	}
}
