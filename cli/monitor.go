package cli

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	monitorv1 "github.com/inorbithr/ahto/sdk/go/ahto/monitor/v1"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/monitor"
	"github.com/inorbithr/ahto/src/records"
	"github.com/inorbithr/ahto/src/settings"
)

// monitorService is the monitor service over the settings service, which saves the monitors
// added through it (monitor.Store). Only `ahto serve` starts its loop (gateway).
func monitorService(ctx context.Context, _ *ucli.Command, cfg Settings, set *settings.Server, who *signIn) (*monitor.Service, error) {
	return monitor.New(ctx, monitor.Options{
		Settings: cfg.Monitors,
		Dir:      cfg.Monitors.Dir,
		Store:    set,
		Public:   cfg.Public,
		Admin:    who.admin,
	})
}

// withMonitors calls fn with the monitor service of the running gateway: the monitors run
// there, so the command never opens anything itself.
func withMonitors(ctx context.Context, cmd *ucli.Command, fn func(context.Context, monitorv1.MonitorServiceClient) error) error {
	cfg, _ := config.FromContext[Settings](ctx)
	return plain(callGateway(ctx, cfg, gatewayTarget(cfg, cmd), true, "", monitorv1.NewMonitorServiceClient, fn))
}

// MonitorCommand returns the "monitor" command: the checks the gateway runs, their state
// and history (atlas/rfc/0057), the same data as the MonitorService and the MCP tools.
func MonitorCommand() *ucli.Command {
	return &ucli.Command{
		Name:        "monitor",
		Usage:       "list, add, change and remove the checks the gateway runs, and read their history",
		Description: "A monitor checks an HTTP URL, a TCP host:port or a gRPC server on a timer and says up or down. It is down after fail_after misses in a row and up again after one pass. The gateway runs the checks, so a running `ahto serve` is needed, at --listen or protocol.listen.",
		Category:    "Gateway",
		Flags:       []ucli.Flag{gatewayFlag("host:port of the running gateway")},
		Commands:    []*ucli.Command{monitorList(), monitorAdd(), monitorChange(), monitorPause("pause", "stop checking a monitor and keep its history", true), monitorPause("resume", "check a paused monitor again", false), monitorRemove(), monitorRun(), monitorLastFailure(), monitorRuns(), monitorSeries(), monitorSummary()},
	}
}

func healthName(h monitorv1.Health) string {
	return strings.ToLower(strings.TrimPrefix(h.String(), "HEALTH_"))
}

func monitorList() *ucli.Command {
	return &ucli.Command{
		Name: "list", Usage: "list the monitors with their health", Flags: []ucli.Flag{outputFlag()},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			return withMonitors(ctx, cmd, func(ctx context.Context, c monitorv1.MonitorServiceClient) error {
				all := &monitorv1.ListMonitorsResponse{}
				req := &monitorv1.ListMonitorsRequest{PageSize: maxPage}
				err := pages(func(tok string) (string, error) {
					req.PageToken = tok
					out, err := c.ListMonitors(ctx, req)
					all.Monitors, all.TotalSize = append(all.Monitors, out.GetMonitors()...), out.GetTotalSize()
					return out.GetNextPageToken(), err
				})
				if err != nil {
					return err
				}
				t := newTable(len(all.GetMonitors()), "NAME", "HEALTH", "KIND", "EVERY", "LAST RUN", "TARGET")
				for _, m := range all.GetMonitors() {
					last := "-"
					if m.GetLastRunAt() != nil {
						last = m.GetLastRunAt().AsTime().Local().Format(time.TimeOnly)
					}
					t.Add(m.GetName(), healthName(m.GetHealth()), strings.ToLower(strings.TrimPrefix(m.GetKind().String(), "MONITOR_KIND_")),
						(time.Duration(m.GetIntervalSecs()) * time.Second).String(), last, records.Dash(m.GetTarget()))
				}
				return printProto(cmd, all.GetMonitors(), all, t)
			})
		},
	}
}

// monitorFlags are the fields a monitor has besides its name and target.
func monitorFlags(interval int) []ucli.Flag {
	return []ucli.Flag{
		&ucli.IntFlag{Name: "interval", Usage: "seconds between checks, 30 to 86400", Value: interval},
		&ucli.IntFlag{Name: "timeout-ms", Usage: "give up after this many milliseconds; 0 is 5000"},
		&ucli.IntFlag{Name: "expect-status", Usage: "http: the status that passes; 0 is any 2xx"},
		&ucli.IntFlag{Name: "max-ms", Usage: "a pass slower than this fails; 0 is no ceiling"},
		&ucli.IntFlag{Name: "fail-after", Usage: "misses in a row before down, 1 to 5; 0 is 2"},
		&ucli.BoolFlag{Name: "private", Usage: "the target may be a loopback, private or link-local address"},
		&ucli.StringSliceFlag{Name: "tag", Usage: "key=value; repeat for more"},
	}
}

// monitorFields reads monitorFlags.
func monitorFields(cmd *ucli.Command) (*monitorv1.Monitor, error) {
	tags := map[string]string{}
	for _, kv := range cmd.StringSlice("tag") {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			return nil, fmt.Errorf("--tag %q is not key=value", kv)
		}
		tags[k] = v
	}
	return &monitorv1.Monitor{
		IntervalSecs: uint32(cmd.Int("interval")), TimeoutMs: uint32(cmd.Int("timeout-ms")), ExpectStatus: uint32(cmd.Int("expect-status")),
		MaxMs: uint32(cmd.Int("max-ms")), FailAfter: uint32(cmd.Int("fail-after")), Private: cmd.Bool("private"), Tags: tags,
	}, nil
}

// monitorOne prints one monitor.
func monitorOne(cmd *ucli.Command, out proto.Message, m *monitorv1.Monitor) error {
	t := newTable(2, "ID", "NAME", "HEALTH")
	t.Add(m.GetId(), m.GetName(), healthName(m.GetHealth()))
	return printProto(cmd, []*monitorv1.Monitor{m}, out, t)
}

func updateMonitor(ctx context.Context, cmd *ucli.Command, m *monitorv1.Monitor, fields ...string) error {
	return withMonitors(ctx, cmd, func(ctx context.Context, c monitorv1.MonitorServiceClient) error {
		out, err := c.UpdateMonitor(ctx, &monitorv1.UpdateMonitorRequest{
			Id: cmd.Args().First(), Monitor: m, UpdateMask: &fieldmaskpb.FieldMask{Paths: fields},
		})
		if err != nil {
			return err
		}
		return monitorOne(cmd, out, out.GetMonitor())
	})
}

func monitorChange() *ucli.Command {
	return &ucli.Command{
		Name: "change", Usage: "change a monitor", ArgsUsage: "<id or name>",
		Description: "Only the flags you give change. --tag replaces all tags. The history stays, but another --target starts a new one and deletes the old. After a change of the target or of what passes, the health is unknown until the next check.",
		Flags: append([]ucli.Flag{
			&ucli.StringFlag{Name: "name", Usage: "the new name"},
			&ucli.StringFlag{Name: "target", Usage: "the new URL or host:port, of the same kind"},
		}, append(monitorFlags(0), outputFlag())...),
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			if cmd.Args().Len() != 1 {
				return fmt.Errorf("monitor change takes an id or a name")
			}
			m, err := monitorFields(cmd)
			if err != nil {
				return err
			}
			m.Name, m.Target = cmd.String("name"), cmd.String("target")
			var fields []string
			for _, f := range [][2]string{
				{"name", "name"}, {"target", "target"}, {"interval", "interval_secs"}, {"timeout-ms", "timeout_ms"}, {"expect-status", "expect_status"},
				{"max-ms", "max_ms"}, {"fail-after", "fail_after"}, {"private", "private"}, {"tag", "tags"},
			} {
				if cmd.IsSet(f[0]) {
					fields = append(fields, f[1])
				}
			}
			if len(fields) == 0 {
				return fmt.Errorf("monitor change needs a flag that says what to change; see ahto monitor change --help")
			}
			return updateMonitor(ctx, cmd, m, fields...)
		},
	}
}

func monitorPause(name, usage string, on bool) *ucli.Command {
	return &ucli.Command{
		Name: name, Usage: usage, ArgsUsage: "<id or name>", Flags: []ucli.Flag{outputFlag()},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			if cmd.Args().Len() != 1 {
				return fmt.Errorf("monitor %s takes an id or a name", name)
			}
			return updateMonitor(ctx, cmd, &monitorv1.Monitor{Paused: on}, "paused")
		},
	}
}

func monitorAdd() *ucli.Command {
	return &ucli.Command{
		Name: "add", Usage: "add a monitor", ArgsUsage: "<name> <url or host:port>",
		Description: "A target that starts with http:// or https:// is an HTTP check, one with grpc:// or grpcs:// (with TLS) asks a gRPC server for its health (/name behind the port asks for one service), anything else is a TCP check. The interval is at least 30 seconds. A loopback, private or link-local address needs --private and the setting monitors.allow_private.",
		Flags:       append(monitorFlags(60), outputFlag()),
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			if cmd.Args().Len() != 2 {
				return fmt.Errorf("monitor add takes a name and a target")
			}
			target := cmd.Args().Get(1)
			kind := monitorv1.MonitorKind_MONITOR_KIND_TCP
			switch scheme, _, _ := strings.Cut(target, "://"); scheme {
			case "http", "https":
				kind = monitorv1.MonitorKind_MONITOR_KIND_HTTP
			case "grpc", "grpcs":
				kind = monitorv1.MonitorKind_MONITOR_KIND_GRPC
			}
			m, err := monitorFields(cmd)
			if err != nil {
				return err
			}
			m.Name, m.Kind, m.Target = cmd.Args().First(), kind, target
			return withMonitors(ctx, cmd, func(ctx context.Context, c monitorv1.MonitorServiceClient) error {
				out, err := c.AddMonitor(ctx, &monitorv1.AddMonitorRequest{Monitor: m})
				if err != nil {
					return err
				}
				return monitorOne(cmd, out, out.GetMonitor())
			})
		},
	}
}

func monitorRemove() *ucli.Command {
	return &ucli.Command{
		Name: "remove", Usage: "remove a monitor and its history", ArgsUsage: "<id or name>", Flags: []ucli.Flag{outputFlag()},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			if cmd.Args().Len() != 1 {
				return fmt.Errorf("monitor remove takes an id or a name")
			}
			return withMonitors(ctx, cmd, func(ctx context.Context, c monitorv1.MonitorServiceClient) error {
				out, err := c.RemoveMonitor(ctx, &monitorv1.RemoveMonitorRequest{Id: cmd.Args().First()})
				if err != nil {
					return err
				}
				t := newTable(1, "REMOVED")
				t.Add(cmd.Args().First())
				return printProto(cmd, []*monitorv1.RemoveMonitorResponse{out}, out, t)
			})
		},
	}
}

func monitorRuns() *ucli.Command {
	return &ucli.Command{
		Name: "runs", Usage: "list the runs of a monitor, newest first", ArgsUsage: "<id or name>",
		Flags: []ucli.Flag{&ucli.IntFlag{Name: "limit", Usage: "the newest this many runs", Value: 50}, outputFlag()},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			if cmd.Args().Len() != 1 {
				return fmt.Errorf("monitor runs takes an id or a name")
			}
			return withMonitors(ctx, cmd, func(ctx context.Context, c monitorv1.MonitorServiceClient) error {
				out, err := c.ListRuns(ctx, &monitorv1.ListRunsRequest{Id: cmd.Args().First(), PageSize: int32(cmd.Int("limit"))})
				if err != nil {
					return err
				}
				t := newTable(len(out.GetRuns()), "AT", "OK", "MS", "STATUS", "ERROR")
				for _, r := range out.GetRuns() {
					addRun(&t, r)
				}
				return printProto(cmd, out.GetRuns(), out, t)
			})
		},
	}
}

func addRun(t *records.Table, r *monitorv1.Run) {
	t.Add(r.GetAt().AsTime().Local().Format(time.DateTime), strconv.FormatBool(r.GetOk()), strconv.Itoa(int(r.GetLatencyMs())),
		records.Dash(strconv.Itoa(int(r.GetStatusClass()))), strings.ToLower(strings.TrimPrefix(r.GetErrorClass().String(), "ERROR_CLASS_")))
}

func monitorRun() *ucli.Command {
	return &ucli.Command{
		Name: "run", Usage: "check a monitor now and keep the result in its history", ArgsUsage: "<id or name>",
		Flags:       []ucli.Flag{&ucli.BoolFlag{Name: "parts", Usage: "show the time in parts: name, connection, TLS, wait, receive"}, outputFlag()},
		Description: "The same check the schedule runs, out of turn. A monitor runs once at most every 5 seconds this way.",
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			if cmd.Args().Len() != 1 {
				return fmt.Errorf("monitor run takes an id or a name")
			}
			return withMonitors(ctx, cmd, func(ctx context.Context, c monitorv1.MonitorServiceClient) error {
				out, err := c.RunOnce(ctx, &monitorv1.RunOnceRequest{Id: cmd.Args().First(), Parts: cmd.Bool("parts")})
				if err != nil {
					return err
				}
				t := newTable(1, "AT", "OK", "MS", "STATUS", "ERROR")
				addRun(&t, out.GetRun())
				if p := out.GetParts(); p != nil {
					t = newTable(1, "NAME MS", "CONNECT MS", "TLS MS", "WAIT MS", "RECEIVE MS")
					t.Add(partsRow(p)...)
				}
				return printProto(cmd, []*monitorv1.Run{out.GetRun()}, out, t)
			})
		},
	}
}

func partsRow(p *monitorv1.Parts) []string {
	var row []string
	for _, ms := range []uint32{p.GetDnsMs(), p.GetConnectMs(), p.GetTlsMs(), p.GetWaitMs(), p.GetReceiveMs()} {
		row = append(row, strconv.Itoa(int(ms)))
	}
	return row
}

func monitorLastFailure() *ucli.Command {
	return &ucli.Command{
		Name: "last-failure", Usage: "the last failed check of a monitor and what the server said", ArgsUsage: "<id or name>", Flags: []ucli.Flag{outputFlag()},
		Description: "The text is a stranger's: short, with known secrets masked, and only of a public address. It is kept until the monitor changes or ahto restarts.",
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			if cmd.Args().Len() != 1 {
				return fmt.Errorf("monitor last-failure takes an id or a name")
			}
			return withMonitors(ctx, cmd, func(ctx context.Context, c monitorv1.MonitorServiceClient) error {
				out, err := c.GetLastFailure(ctx, &monitorv1.GetLastFailureRequest{Id: cmd.Args().First()})
				if err != nil {
					return err
				}
				t := newTable(0, "FIELD", "VALUE")
				var rows []*monitorv1.LastFailure
				if f := out.GetFailure(); f != nil {
					rows = append(rows, f)
					code := f.GetGrpcStatus()
					if f.GetHttpStatus() != 0 {
						code = strconv.Itoa(int(f.GetHttpStatus()))
					}
					t.Add("at", f.GetAt().AsTime().Local().Format(time.DateTime))
					t.Add("error", strings.ToLower(strings.TrimPrefix(f.GetErrorClass().String(), "ERROR_CLASS_")))
					t.Add("status", records.Dash(code))
					t.Add("ms: all, name, connect, tls, wait, receive", strconv.Itoa(int(f.GetLatencyMs()))+", "+strings.Join(partsRow(f.GetParts()), ", "))
					t.Add("the server said", records.Dash(f.GetText()))
				}
				return printProto(cmd, rows, out, t)
			})
		},
	}
}

func monitorSeries() *ucli.Command {
	return &ucli.Command{
		Name: "series", Usage: "the runs of a monitor in equal buckets", ArgsUsage: "<id or name>",
		Flags: []ucli.Flag{
			&ucli.IntFlag{Name: "window", Usage: "seconds to read, ending now; 0 is 86400"},
			&ucli.IntFlag{Name: "buckets", Usage: "number of buckets, 1 to 500; 0 is 96"}, outputFlag(),
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			if cmd.Args().Len() != 1 {
				return fmt.Errorf("monitor series takes an id or a name")
			}
			return withMonitors(ctx, cmd, func(ctx context.Context, c monitorv1.MonitorServiceClient) error {
				out, err := c.GetSeries(ctx, &monitorv1.GetSeriesRequest{Id: cmd.Args().First(), WindowSecs: uint32(cmd.Int("window")), Buckets: uint32(cmd.Int("buckets"))})
				if err != nil {
					return err
				}
				t := newTable(len(out.GetBuckets()), "START", "RUNS", "PASSES", "P50", "P95")
				for _, b := range out.GetBuckets() {
					t.Add(b.GetStart().AsTime().Local().Format(time.DateTime), strconv.Itoa(int(b.GetRuns())), strconv.Itoa(int(b.GetPasses())),
						strconv.Itoa(int(b.GetP50Ms())), strconv.Itoa(int(b.GetP95Ms())))
				}
				return printProto(cmd, out.GetBuckets(), out, t)
			})
		},
	}
}

func monitorSummary() *ucli.Command {
	return &ucli.Command{
		Name: "summary", Usage: "uptime and latency of a monitor over 24 hours, 7 days and 14 days", ArgsUsage: "<id or name>",
		Flags: []ucli.Flag{outputFlag()},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			if cmd.Args().Len() != 1 {
				return fmt.Errorf("monitor summary takes an id or a name")
			}
			return withMonitors(ctx, cmd, func(ctx context.Context, c monitorv1.MonitorServiceClient) error {
				out, err := c.GetSummary(ctx, &monitorv1.GetSummaryRequest{Id: cmd.Args().First()})
				if err != nil {
					return err
				}
				t := newTable(len(out.GetWindows()), "WINDOW", "RUNS", "UPTIME", "P50", "P95")
				for _, w := range out.GetWindows() {
					up := "-"
					if w.GetRuns() > 0 {
						up = strconv.FormatFloat(w.GetUptime()*100, 'f', 2, 64) + "%"
					}
					t.Add((time.Duration(w.GetSeconds()) * time.Second).String(), strconv.Itoa(int(w.GetRuns())), up, strconv.Itoa(int(w.GetP50Ms())), strconv.Itoa(int(w.GetP95Ms())))
				}
				return printProto(cmd, out.GetWindows(), out, t)
			})
		},
	}
}
