package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/forge"
	"github.com/inorbithr/ahto/src/inproc"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/clientidem"
	"github.com/inorbithr/ahto/src/protocol/transcode"
	"github.com/inorbithr/ahto/src/records"
	"github.com/inorbithr/ahto/src/task"
)

// TaskCommand returns the "task" command: the node's task tree (atlas/rfc/0020). It
// opens the task store in this process, or, when another process holds the file (a
// running `ahto serve`), calls that gateway's gRPC port.
func TaskCommand() *ucli.Command {
	return &ucli.Command{
		Name:        "task",
		Usage:       "list, add, change and plan the tasks of this node",
		Description: "The store is opened here, or, while `ahto serve` holds it, reached through the gateway at --listen or protocol.listen.",
		Category:    "Agents and peers",
		Flags: []ucli.Flag{
			gatewayFlag("host:port of a running gateway to call instead of opening the store"),
		},
		Commands: []*ucli.Command{
			taskList(), taskTree(), taskGet(), taskAdd(), taskUpdate(), taskMove(), taskState(),
			taskLink(), taskSync(), taskReady(), taskRollup(), taskPlan(), taskChain(), taskLate(), taskExport(), taskImport(), taskRole(),
		},
	}
}

func taskList() *ucli.Command {
	return &ucli.Command{
		Name:      "list",
		Usage:     "list tasks: the roots, or the children of a task",
		ArgsUsage: "[parent-id]",
		Flags: []ucli.Flag{
			&ucli.IntFlag{Name: "depth", Usage: "levels below the parent; 0 is every level"},
			&ucli.StringSliceFlag{Name: "state", Usage: "only these states: backlog, ready, doing, review, done, dropped; comma-separated or repeated"},
			&ucli.StringFlag{Name: "label", Usage: "only tasks with this label"},
			&ucli.StringFlag{Name: "assignee", Usage: "only tasks of this assignee"},
			&ucli.StringFlag{Name: "repo", Usage: "only tasks about this repository id"},
			folderFlag(),
			&ucli.BoolFlag{Name: "deleted", Usage: "include removed tasks"},
			outputFlag(),
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			states, err := parseStates(cmd.StringSlice("state"))
			if err != nil {
				return err
			}
			folder, err := absFolder(cmd.String("folder"))
			if err != nil {
				return err
			}
			req := &taskv1.ListTasksRequest{
				ParentId: cmd.Args().First(), Depth: int32(cmd.Int("depth")), Roots: cmd.Args().First() == "" && cmd.Int("depth") == 0 && folder == "",
				States: states, Label: cmd.String("label"), Assignee: cmd.String("assignee"),
				RepositoryId: cmd.String("repo"), IncludeDeleted: cmd.Bool("deleted"), PageSize: maxPage, Folder: folder,
			}
			return withTasks(ctx, cmd, func(tc taskv1.TaskServiceClient) error {
				all := &taskv1.ListTasksResponse{}
				err := pages(func(tok string) (string, error) {
					req.PageToken = tok
					out, err := tc.ListTasks(ctx, req)
					all.Tasks, all.Total, all.Hint = append(all.Tasks, out.GetTasks()...), out.GetTotal(), out.GetHint()
					return out.GetNextPageToken(), err
				})
				if err != nil {
					return err
				}
				printHint(cmd, all.GetHint())
				return printTasks(cmd, all.GetTasks(), all)
			})
		},
	}
}

func taskTree() *ucli.Command {
	return &ucli.Command{
		Name:      "tree",
		Usage:     "print a task and its subtree with roll-ups, or every root's",
		ArgsUsage: "[id]",
		Flags: []ucli.Flag{
			&ucli.IntFlag{Name: "depth", Usage: "levels below the task; 0 is every level"},
			&ucli.BoolFlag{Name: "deleted", Usage: "include removed tasks"},
			outputFlag(),
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			req := &taskv1.GetTreeRequest{Id: cmd.Args().First(), Depth: int32(cmd.Int("depth")), IncludeDeleted: cmd.Bool("deleted"), PageSize: maxPage}
			return withTasks(ctx, cmd, func(tc taskv1.TaskServiceClient) error {
				all := &taskv1.GetTreeResponse{}
				err := pages(func(tok string) (string, error) {
					req.PageToken = tok
					out, err := tc.GetTree(ctx, req)
					all.Nodes, all.Total = append(all.Nodes, out.GetNodes()...), out.GetTotal()
					return out.GetNextPageToken(), err
				})
				if err != nil {
					return err
				}
				t := newTable(len(all.GetNodes()), "ID", "STATE", "HOURS", "DUE", "DONE", "TITLE")
				for _, n := range all.GetNodes() {
					k, r := n.GetTask(), n.GetRollup()
					done := "-"
					if r.GetTotal() > 0 {
						done = fmt.Sprintf("%d/%d", r.GetDone(), r.GetTotal())
					}
					t.Add(k.GetId(), stateName(k.GetState()), hours(k.GetHours()), records.Dash(k.GetDueOn()), done, strings.Repeat("  ", int(n.GetDepth()))+k.GetTitle())
				}
				return printProto(cmd, all.GetNodes(), all, t)
			})
		},
	}
}

func taskGet() *ucli.Command {
	return &ucli.Command{
		Name:      "get",
		Usage:     "print one task with its path, roll-up and links",
		ArgsUsage: "<id>",
		Flags:     []ucli.Flag{outputFlag()},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			id, err := needID(cmd, "get")
			if err != nil {
				return err
			}
			return withTasks(ctx, cmd, func(tc taskv1.TaskServiceClient) error {
				out, err := tc.GetTask(ctx, &taskv1.GetTaskRequest{Id: id})
				if err != nil {
					return err
				}
				k, r := out.GetTask(), out.GetRollup()
				path := make([]string, 0, len(out.GetPath()))
				for _, p := range out.GetPath() {
					path = append(path, p.GetTitle())
				}
				t := newTable(16, "FIELD", "VALUE")
				t.Add("id", k.GetId())
				t.Add("title", k.GetTitle())
				t.Add("path", records.Dash(strings.Join(path, " / ")))
				t.Add("state", stateName(k.GetState()))
				t.Add("hours", hours(k.GetHours()))
				t.Add("size", records.Dash(k.GetSize()))
				t.Add("start_on", records.Dash(k.GetStartOn()))
				t.Add("due_on", records.Dash(k.GetDueOn()))
				t.Add("labels", records.Dash(strings.Join(k.GetLabels(), ",")))
				t.Add("assignee", records.Dash(k.GetAssignee()))
				t.Add("repository_id", records.Dash(k.GetRepositoryId()))
				t.Add("version", k.GetVersion())
				addTaskFields(&t, k)
				addIssueRows(&t, k.GetIssue())
				t.Add("children", fmt.Sprintf("%d (%d open)", out.GetChildren(), out.GetOpenChildren()))
				t.Add("rollup", fmt.Sprintf("%d tasks, %d done, %d dropped, %s hours, latest due %s", r.GetTotal(), r.GetDone(), r.GetDropped(), hours(r.GetHours()), records.Dash(r.GetLatestDueOn())))
				for _, l := range out.GetLinks() {
					t.Add(linkName(l.GetKind()), fmt.Sprintf("%s -> %s %q (%s)", l.GetFromId(), l.GetToId(), l.GetTitle(), stateName(l.GetState())))
				}
				t.Add("comments", strconv.Itoa(int(out.GetComments())))
				return printProto(cmd, []*taskv1.GetTaskResponse{out}, out, t)
			})
		},
	}
}

// taskShown are the task fields get prints as rows of their own (or as the path); every
// other field that is set is printed by addTaskFields, so the text answer has what the
// json and MCP answers have: the fields of the Task message, not a second list of them.
var taskShown = map[protoreflect.Name]bool{
	"id": true, "title": true, "parent_id": true, "rank": true, "state": true, "hours": true, "size": true,
	"start_on": true, "due_on": true, "labels": true, "assignee": true, "repository_id": true, "version": true, "issue": true,
}

// addTaskFields adds a row for each set field of k that taskShown leaves out (pr,
// acceptance, evidence, body and the rest), in field order.
func addTaskFields(t *table, k *taskv1.Task) {
	k.ProtoReflect().Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		if taskShown[fd.Name()] {
			return true
		}
		var val string
		switch {
		case fd.IsList():
			parts := make([]string, 0, v.List().Len())
			for i := 0; i < v.List().Len(); i++ {
				parts = append(parts, v.List().Get(i).String())
			}
			val = strings.Join(parts, "; ")
		case fd.Message() != nil:
			if ts, ok := v.Message().Interface().(*timestamppb.Timestamp); ok {
				val = ts.AsTime().Format(time.RFC3339)
			}
		default:
			val = v.String()
		}
		t.Add(string(fd.Name()), records.Dash(val))
		return true
	})
}

// fieldFlags are the fields add and update set, each with the update_mask path it
// names. A flag holds the value it parsed, so each command gets its own.
func fieldFlags() []struct {
	flag ucli.Flag
	path string
} {
	return []struct {
		flag ucli.Flag
		path string
	}{
		{&ucli.StringFlag{Name: "title", Usage: "the title"}, "title"},
		{&ucli.StringFlag{Name: "body", Usage: "the description"}, "body"},
		{&ucli.StringFlag{Name: "size", Usage: "a size such as s, m or l"}, "size"},
		{&ucli.FloatFlag{Name: "hours", Usage: "the estimate in hours"}, "hours"},
		{&ucli.StringFlag{Name: "start", Usage: "the first day work may start, YYYY-MM-DD"}, "start_on"},
		{&ucli.StringFlag{Name: "due", Usage: "the due day, YYYY-MM-DD"}, "due_on"},
		{&ucli.StringSliceFlag{Name: "label", Usage: "a label; repeat for more"}, "labels"},
		{&ucli.StringSliceFlag{Name: "folder", Usage: "a folder the task is about, such as a project's working folder (. is this one); repeat for more"}, "folders"},
		{&ucli.StringFlag{Name: "assignee", Usage: "who does it"}, "assignee"},
		{&ucli.StringFlag{Name: "repo", Usage: "the repository id it is about"}, "repository_id"},
		{&ucli.StringSliceFlag{Name: "accept", Usage: "an acceptance criterion; repeat for more"}, "acceptance"},
		{&ucli.StringFlag{Name: "issue", Usage: "link a GitHub issue: owner/repo#123 or its address; create files one on the task's repository (tasks.issues.repos must list it); none removes the link"}, "issue"},
	}
}

// fields reads the field flags into a task, and the mask paths of those that are set.
func fields(cmd *ucli.Command) (*taskv1.Task, []string, error) {
	t := &taskv1.Task{
		Title: cmd.String("title"), Body: cmd.String("body"), Size: cmd.String("size"), Hours: cmd.Float("hours"),
		StartOn: cmd.String("start"), DueOn: cmd.String("due"), Labels: cmd.StringSlice("label"),
		Assignee: cmd.String("assignee"), RepositoryId: cmd.String("repo"), Acceptance: cmd.StringSlice("accept"),
	}
	for _, f := range cmd.StringSlice("folder") {
		abs, err := absFolder(f)
		if err != nil {
			return nil, nil, err
		}
		t.Folders = append(t.Folders, abs)
	}
	if v := strings.TrimSpace(cmd.String("issue")); v != "" && v != "none" && v != issueCreate {
		repo, n, err := forge.ParseIssueRef(v)
		if err != nil {
			return nil, nil, fmt.Errorf("--issue: %w", err)
		}
		t.Issue = &taskv1.IssueRef{Kind: "github_issue", Repo: repo, Number: n}
	}
	var paths []string
	for _, f := range fieldFlags() {
		if cmd.IsSet(f.flag.Names()[0]) && (f.path != "issue" || !wantsIssue(cmd)) {
			paths = append(paths, f.path)
		}
	}
	return t, paths, nil
}

// issueCreate is the value of --issue that files a new issue instead of linking one.
const issueCreate = "create"

// wantsIssue says whether --issue asks to file an issue (nothing files one otherwise).
func wantsIssue(cmd *ucli.Command) bool { return strings.TrimSpace(cmd.String("issue")) == issueCreate }

func flagsOf(skip string, more ...ucli.Flag) []ucli.Flag {
	var out []ucli.Flag
	for _, f := range fieldFlags() {
		if f.flag.Names()[0] != skip {
			out = append(out, f.flag)
		}
	}
	return append(out, more...)
}

func taskAdd() *ucli.Command {
	return &ucli.Command{
		Name:      "add",
		Usage:     "add a task",
		ArgsUsage: "<title>",
		Flags: flagsOf("title",
			&ucli.StringFlag{Name: "parent", Usage: "the parent task's id; none makes a root"},
			&ucli.StringFlag{Name: "state", Usage: "backlog (the default) or ready"},
			&ucli.StringFlag{Name: "before", Usage: "place it before this sibling"},
			&ucli.StringFlag{Name: "after", Usage: "place it after this sibling"},
			outputFlag(),
		),
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			title := strings.Join(cmd.Args().Slice(), " ")
			if title == "" {
				return errors.New("give the title: ahto task add <title>")
			}
			k, _, err := fields(cmd)
			if err != nil {
				return err
			}
			state, err := parseState(cmd.String("state"), true)
			if err != nil {
				return err
			}
			req := &taskv1.AddTaskRequest{
				ParentId: cmd.String("parent"), Title: title, Body: k.Body, State: state, Size: k.Size, Hours: k.Hours,
				StartOn: k.StartOn, DueOn: k.DueOn, Labels: k.Labels, Folders: k.Folders, Assignee: k.Assignee, RepositoryId: k.RepositoryId,
				Acceptance: k.Acceptance, BeforeId: cmd.String("before"), AfterId: cmd.String("after"), Issue: k.Issue, IssueCreate: wantsIssue(cmd),
			}
			return withTasks(ctx, cmd, func(tc taskv1.TaskServiceClient) error {
				out, err := tc.AddTask(ctx, req)
				if err != nil {
					return err
				}
				if e := out.GetIssueError(); e != "" {
					_, _ = fmt.Fprintln(cmd.Root().ErrWriter, "the task is added, but no issue was filed: "+e)
				}
				printPoints(cmd, out.GetPoints())
				return printTasks(cmd, []*taskv1.Task{out.GetTask()}, out)
			})
		},
	}
}

// expectFlag is the version a change is made against; a newer one refuses it.
func expectFlag() ucli.Flag {
	return &ucli.StringFlag{Name: "expect", Usage: "the version the change is made against (from get); a newer one refuses it"}
}

func taskUpdate() *ucli.Command {
	return &ucli.Command{
		Name:      "update",
		Usage:     "change the fields of a task named by flags",
		ArgsUsage: "<id>",
		Flags: flagsOf("", &ucli.StringFlag{Name: "form", Usage: "on a root task: off, tell or refuse ready and doing until a task says what done means (needs admin)"},
			expectFlag(), outputFlag()),
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			id, err := needID(cmd, "update")
			if err != nil {
				return err
			}
			k, paths, err := fields(cmd)
			if err != nil {
				return err
			}
			if cmd.IsSet("form") {
				k.Form, paths = cmd.String("form"), append(paths, "form")
			}
			if len(paths) == 0 && !wantsIssue(cmd) {
				return errors.New("name a field to change, such as --title or --due")
			}
			req := &taskv1.UpdateTaskRequest{Id: id, ExpectedVersion: cmd.String("expect"), Task: k, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths}}
			return withTasks(ctx, cmd, func(tc taskv1.TaskServiceClient) error {
				var out interface {
					proto.Message
					GetTask() *taskv1.Task
				}
				if len(paths) > 0 {
					var err error
					if out, err = tc.UpdateTask(ctx, req); err != nil {
						return err
					}
				}
				if wantsIssue(cmd) {
					made, err := tc.CreateTaskIssue(ctx, &taskv1.CreateTaskIssueRequest{Id: id})
					if err != nil {
						return err
					}
					out = made
				}
				if u, ok := out.(*taskv1.UpdateTaskResponse); ok {
					printPoints(cmd, u.GetPoints())
				}
				return printTasks(cmd, []*taskv1.Task{out.GetTask()}, out)
			})
		},
	}
}

func taskMove() *ucli.Command {
	return &ucli.Command{
		Name:      "move",
		Usage:     "move a task under another parent, or among its siblings",
		ArgsUsage: "<id>",
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "parent", Usage: "the new parent's id; none makes it a root"},
			&ucli.StringFlag{Name: "before", Usage: "place it before this sibling"},
			&ucli.StringFlag{Name: "after", Usage: "place it after this sibling"},
			expectFlag(), outputFlag(),
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			id, err := needID(cmd, "move")
			if err != nil {
				return err
			}
			req := &taskv1.MoveTaskRequest{Id: id, ExpectedVersion: cmd.String("expect"), ParentId: cmd.String("parent"), BeforeId: cmd.String("before"), AfterId: cmd.String("after")}
			return withTasks(ctx, cmd, func(tc taskv1.TaskServiceClient) error {
				out, err := tc.MoveTask(ctx, req)
				if err != nil {
					return err
				}
				return printTasks(cmd, []*taskv1.Task{out.GetTask()}, out)
			})
		},
	}
}

func taskState() *ucli.Command {
	return &ucli.Command{
		Name:        "state",
		Usage:       "set a task's state",
		Description: "done needs --evidence or --pr; dropped needs --reason. --force-reason passes a guard that may be forced.",
		ArgsUsage:   "<id> <backlog|ready|doing|review|done|dropped>",
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "reason", Usage: "why: needed to drop a task"},
			&ucli.StringSliceFlag{Name: "evidence", Usage: "what shows it is done; repeat for more"},
			&ucli.StringFlag{Name: "pr", Usage: "the pull request that did it"},
			&ucli.StringFlag{Name: "force-reason", Usage: "pass a guard that may be forced, saying why"},
			&ucli.StringFlag{Name: "body", Usage: "write the description in the same call, before the state"},
			&ucli.StringSliceFlag{Name: "accept", Usage: "write the acceptance criteria in the same call; repeat for more"},
			expectFlag(), outputFlag(),
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			id, err := needID(cmd, "state")
			if err != nil {
				return err
			}
			state, err := parseState(cmd.Args().Get(1), false)
			if err != nil {
				return err
			}
			req := &taskv1.SetStateRequest{
				Id: id, ExpectedVersion: cmd.String("expect"), State: state, Reason: cmd.String("reason"),
				Evidence: cmd.StringSlice("evidence"), Pr: cmd.String("pr"), ForceReason: cmd.String("force-reason"),
				Body: cmd.String("body"), Acceptance: cmd.StringSlice("accept"),
			}
			return withTasks(ctx, cmd, func(tc taskv1.TaskServiceClient) error {
				out, err := tc.SetState(ctx, req)
				if err != nil {
					return err
				}
				printPoints(cmd, out.GetPoints())
				return printTasks(cmd, []*taskv1.Task{out.GetTask()}, out)
			})
		},
	}
}

func taskLink() *ucli.Command {
	return &ucli.Command{
		Name:      "link",
		Usage:     "link two tasks: from depends on to, by default",
		ArgsUsage: "<from-id> <to-id>",
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "kind", Value: "depends_on", Usage: "depends_on, relates or duplicates"},
			&ucli.BoolFlag{Name: "remove", Usage: "remove the link instead"},
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			from, to := cmd.Args().Get(0), cmd.Args().Get(1)
			if from == "" || to == "" {
				return errors.New("name both tasks: ahto task link <from-id> <to-id>")
			}
			kind, ok := taskv1.LinkKind_value["LINK_KIND_"+strings.ToUpper(cmd.String("kind"))]
			if !ok || kind == 0 {
				return fmt.Errorf("--kind %q is not one of depends_on, relates, duplicates", cmd.String("kind"))
			}
			return withTasks(ctx, cmd, func(tc taskv1.TaskServiceClient) error {
				var err error
				if cmd.Bool("remove") {
					_, err = tc.RemoveLink(ctx, &taskv1.RemoveLinkRequest{FromId: from, ToId: to, Kind: taskv1.LinkKind(kind)})
				} else {
					_, err = tc.AddLink(ctx, &taskv1.AddLinkRequest{FromId: from, ToId: to, Kind: taskv1.LinkKind(kind)})
				}
				return err
			})
		},
	}
}

func taskReady() *ucli.Command {
	return &ucli.Command{
		Name:      "ready",
		Usage:     "list the tasks that can start now: ready, with every dependency done",
		ArgsUsage: "[parent-id]",
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "assignee", Usage: "only tasks of this assignee"},
			&ucli.StringFlag{Name: "label", Usage: "only tasks with this label"},
			&ucli.StringFlag{Name: "repo", Usage: "only tasks about this repository id"},
			folderFlag(),
			outputFlag(),
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			folder, err := absFolder(cmd.String("folder"))
			if err != nil {
				return err
			}
			req := &taskv1.ListNextRequest{ParentId: cmd.Args().First(), Assignee: cmd.String("assignee"), Label: cmd.String("label"), RepositoryId: cmd.String("repo"), PageSize: maxPage, Folder: folder}
			return withTasks(ctx, cmd, func(tc taskv1.TaskServiceClient) error {
				all := &taskv1.ListNextResponse{}
				err := pages(func(tok string) (string, error) {
					req.PageToken = tok
					out, err := tc.ListNext(ctx, req)
					all.Tasks, all.Hint = append(all.Tasks, out.GetTasks()...), out.GetHint()
					return out.GetNextPageToken(), err
				})
				if err != nil {
					return err
				}
				printHint(cmd, all.GetHint())
				return printTasks(cmd, all.GetTasks(), all)
			})
		},
	}
}

func taskRollup() *ucli.Command {
	return &ucli.Command{
		Name:      "rollup",
		Usage:     "add up a task's subtree: tasks, done, dropped, hours, latest due day",
		ArgsUsage: "<id>",
		Flags:     []ucli.Flag{outputFlag()},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			id, err := needID(cmd, "rollup")
			if err != nil {
				return err
			}
			return withTasks(ctx, cmd, func(tc taskv1.TaskServiceClient) error {
				out, err := tc.GetTask(ctx, &taskv1.GetTaskRequest{Id: id})
				if err != nil {
					return err
				}
				r := out.GetRollup()
				t := newTable(1, "TOTAL", "DONE", "DROPPED", "HOURS", "LATEST_DUE")
				t.Add(strconv.Itoa(int(r.GetTotal())), strconv.Itoa(int(r.GetDone())), strconv.Itoa(int(r.GetDropped())), hours(r.GetHours()), records.Dash(r.GetLatestDueOn()))
				return printProto(cmd, []*taskv1.Rollup{r}, r, t)
			})
		},
	}
}

// planFlags are the capacity and the first day of plan and late.
func planFlags() []ucli.Flag {
	return []ucli.Flag{
		&ucli.FloatFlag{Name: "hours-per-day", Usage: "hours of work a day (default 8)"},
		&ucli.StringFlag{Name: "start", Usage: "the first day of the plan, YYYY-MM-DD (default today, UTC)"},
		outputFlag(),
	}
}

func taskPlan() *ucli.Command {
	return &ucli.Command{
		Name:        "plan",
		Usage:       "fit the open tasks into days before their due days, dependencies first",
		Description: "Each day takes --hours-per-day. The rows below the days are the tasks that miss: overdue, after_due, dependency_cycle or beyond_horizon.",
		ArgsUsage:   "[root-id]",
		Flags:       planFlags(),
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			req := &taskv1.PlanTasksRequest{RootId: cmd.Args().First(), HoursPerDay: cmd.Float("hours-per-day"), StartOn: cmd.String("start"), PageSize: maxPage}
			return withTasks(ctx, cmd, func(tc taskv1.TaskServiceClient) error {
				var all *taskv1.PlanTasksResponse
				err := pages(func(tok string) (string, error) {
					req.PageToken = tok
					out, err := tc.PlanTasks(ctx, req)
					if all == nil {
						all = out
					} else {
						all.Days = append(all.Days, out.GetDays()...)
					}
					return out.GetNextPageToken(), err
				})
				if err != nil {
					return err
				}
				all.NextPageToken = ""
				t := newTable(0, "DAY", "HOURS", "TASK", "DUE", "NOTE", "ID")
				for _, d := range all.GetDays() {
					for _, it := range d.GetItems() {
						note := "-"
						if it.GetEnds() {
							note = "ends"
						}
						t.Add(d.GetDay(), hours(it.GetHours()), it.GetTitle(), records.Dash(it.GetDueOn()), note, it.GetTaskId())
					}
				}
				for _, m := range all.GetMisses() {
					k := m.GetTask()
					note := m.GetReason()
					if e := m.GetEndsOn(); e != "" {
						note += ", ends " + e
					}
					t.Add("-", "-", k.GetTitle(), records.Dash(m.GetDueOn()), note, k.GetId())
				}
				if textOutput(cmd) {
					_, _ = fmt.Fprintf(cmd.Root().ErrWriter, "%d tasks planned (%d without an estimate), the last ends on %s; %d miss\n",
						all.GetPlanned(), all.GetUnestimated(), records.Dash(all.GetEndsOn()), len(all.GetMisses()))
				}
				return printProto(cmd, all.GetDays(), all, t)
			})
		},
	}
}

func taskChain() *ucli.Command {
	return &ucli.Command{
		Name:      "chain",
		Usage:     "the longest chain of dependencies by estimate hours",
		ArgsUsage: "[root-id]",
		Flags:     []ucli.Flag{outputFlag()},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			req := &taskv1.GetChainRequest{RootId: cmd.Args().First(), PageSize: maxPage}
			return withTasks(ctx, cmd, func(tc taskv1.TaskServiceClient) error {
				var all *taskv1.GetChainResponse
				err := pages(func(tok string) (string, error) {
					req.PageToken = tok
					out, err := tc.GetChain(ctx, req)
					if all == nil {
						all = out
					} else {
						all.Tasks = append(all.Tasks, out.GetTasks()...)
					}
					return out.GetNextPageToken(), err
				})
				if err != nil {
					return err
				}
				all.NextPageToken = ""
				t := newTable(len(all.GetTasks()), "HOURS", "DUE", "TITLE", "ID")
				for _, k := range all.GetTasks() {
					t.Add(hours(k.GetHours()), records.Dash(k.GetDueOn()), k.GetTitle(), k.GetId())
				}
				if textOutput(cmd) {
					_, _ = fmt.Fprintf(cmd.Root().ErrWriter, "%d tasks, %s hours", len(all.GetTasks()), hours(all.GetHours()))
					if n := len(all.GetCycleIds()); n > 0 {
						_, _ = fmt.Fprintf(cmd.Root().ErrWriter, "; %d tasks in a dependency cycle left out: %s", n, strings.Join(all.GetCycleIds(), " "))
					}
					_, _ = fmt.Fprintln(cmd.Root().ErrWriter)
				}
				return printProto(cmd, all.GetTasks(), all, t)
			})
		},
	}
}

func taskLate() *ucli.Command {
	return &ucli.Command{
		Name:      "late",
		Usage:     "the open tasks past their due day, and those the plan ends after it",
		ArgsUsage: "[root-id]",
		Flags:     planFlags(),
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			req := &taskv1.ListLateRequest{RootId: cmd.Args().First(), HoursPerDay: cmd.Float("hours-per-day"), StartOn: cmd.String("start"), PageSize: maxPage}
			return withTasks(ctx, cmd, func(tc taskv1.TaskServiceClient) error {
				all := &taskv1.ListLateResponse{}
				err := pages(func(tok string) (string, error) {
					req.PageToken = tok
					out, err := tc.ListLate(ctx, req)
					all.Tasks = append(all.Tasks, out.GetTasks()...)
					return out.GetNextPageToken(), err
				})
				if err != nil {
					return err
				}
				t := newTable(len(all.GetTasks()), "REASON", "ENDS", "DUE", "TITLE", "ID")
				for _, m := range all.GetTasks() {
					k := m.GetTask()
					t.Add(m.GetReason(), records.Dash(m.GetEndsOn()), records.Dash(m.GetDueOn()), k.GetTitle(), k.GetId())
				}
				return printProto(cmd, all.GetTasks(), all, t)
			})
		},
	}
}

func taskExport() *ucli.Command {
	return &ucli.Command{
		Name:        "export",
		Usage:       "write the whole op log as an " + task.Format + " export",
		Description: "To a file, or to stdout. `ahto task import` reads it on any node. The lessons of the roles are private and left out, and the command says how many; a backup passes --include-private.",
		ArgsUsage:   "[file]",
		Flags:       []ucli.Flag{includePrivateFlag()},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			return withTasks(ctx, cmd, func(tc taskv1.TaskServiceClient) error {
				out, err := tc.Export(ctx, &taskv1.ExportRequest{IncludePrivate: cmd.Bool("include-private")})
				if err != nil {
					return err
				}
				opts := transcode.MarshalOptions(true)
				opts.Multiline = true
				raw, err := opts.Marshal(out.GetExport())
				if err != nil {
					return err
				}
				raw = append(raw, '\n')
				// On stderr, so it is seen when the export itself goes to stdout.
				if n := out.GetLessonsWithheld(); n > 0 {
					_, _ = fmt.Fprintf(cmd.Root().ErrWriter, "private lessons left out: %d; this is no full backup. --include-private exports them too (needs the admin grant)\n", n)
				}
				file := cmd.Args().First()
				if file == "" || file == "-" {
					_, err = cmd.Root().Writer.Write(raw)
					return err
				}
				if err := os.WriteFile(file, raw, 0o600); err != nil {
					return err
				}
				_, _ = fmt.Fprintf(cmd.Root().ErrWriter, "wrote %d ops to %s\n", len(out.GetExport().GetOps()), file)
				return nil
			})
		},
	}
}

func taskImport() *ucli.Command {
	return &ucli.Command{
		Name:        "import",
		Usage:       "add the ops of an " + task.Format + " export that this node does not have",
		Description: "The file is what `ahto task export` writes, or the answer of GET /v1/tasks/export; - reads stdin. No other format is read.",
		ArgsUsage:   "<file|->",
		Flags:       []ucli.Flag{outputFlag()},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			file := cmd.Args().First()
			if file == "" {
				return errors.New("name the export: ahto task import <file|->")
			}
			var (
				raw []byte
				err error
			)
			if file == "-" {
				raw, err = io.ReadAll(cmd.Root().Reader)
			} else {
				raw, err = os.ReadFile(file) //nolint:gosec // the export the person names
			}
			if err != nil {
				return err
			}
			ex := &taskv1.TaskExport{}
			if err := protojson.Unmarshal(raw, ex); err != nil {
				// The REST answer wraps the export.
				wrapped := &taskv1.ExportResponse{}
				if protojson.Unmarshal(raw, wrapped) != nil || wrapped.GetExport() == nil {
					return fmt.Errorf("%s is not an %s export: %w", file, task.Format, err)
				}
				ex = wrapped.GetExport()
			}
			return withTasks(ctx, cmd, func(tc taskv1.TaskServiceClient) error {
				out, err := tc.Import(ctx, &taskv1.ImportRequest{Export: ex})
				if err != nil {
					return err
				}
				if n := out.GetLeftOut(); n > 0 {
					_, _ = fmt.Fprintf(cmd.Root().ErrWriter, "left out: %d ops about forgotten notes that this node cannot take on trust (another node's notes, or nothing proves who wrote or forgot them)\n", n)
				}
				t := newTable(1, "ADDED", "SKIPPED", "TASKS")
				t.Add(strconv.Itoa(int(out.GetAdded())), strconv.Itoa(int(out.GetSkipped())), strconv.Itoa(int(out.GetTasks())))
				return printProto(cmd, []*taskv1.ImportResponse{out}, out, t)
			})
		},
	}
}

// maxPage is the page size the commands ask for; they follow every page.
const maxPage = 1000

// pages calls page with each page token until it answers none.
func pages(page func(token string) (string, error)) error {
	tok := ""
	for {
		next, err := page(tok)
		if err != nil || next == "" {
			return err
		}
		tok = next
	}
}

// withTasks calls fn with the task service. It opens the store in this process, as
// `ahto function` opens the lake, with the options `ahto serve` gives it. When another
// process holds the file, most likely a running gateway, it calls that gateway's gRPC
// port at protocol.listen; --listen (or --gateway) names the gateway and skips the store.
func withTasks(ctx context.Context, cmd *ucli.Command, fn func(taskv1.TaskServiceClient) error) error {
	cfg, _ := config.FromContext[Settings](ctx)
	if gatewayDialed(cmd) {
		return plain(viaGateway(ctx, cfg, gatewayTarget(cfg, cmd), fn))
	}
	cfg.Tasks.Limits = storeLimits(cfg)
	st, openErr := task.Open(ctx, cfg.Tasks, taskOptions(cfg))
	if openErr != nil {
		addr := gatewayTarget(cfg, cmd)
		err := viaGateway(ctx, cfg, addr, fn)
		if status.Code(err) == codes.Unavailable {
			return fmt.Errorf("%w; and %w", openErr, dialFailed(addr, err))
		}
		return plain(err)
	}
	defer func() { _ = st.Close() }()
	p, err := inproc.New(inproc.MaxRecvMsgSize(protocol.MaxLocalMsgBytes))
	if err != nil {
		return err
	}
	defer p.Close()
	taskv1.RegisterTaskServiceServer(p, task.NewServer(st, nil).WithIssues(task.NewIssueSync(st, &forge.Client{Token: task.TokenSource(cfg.Tasks.Issues, cfg.Lake.Git)}, cfg.Tasks.Issues)))
	p.Serve()
	return plain(fn(taskv1.NewTaskServiceClient(p.Direct)))
}

// viaGateway calls fn with the task service of the gateway at addr through callGateway,
// with the loopback write token and the local sign-in: a loopback gateway with identity off
// refuses a write (add, update, self-review --write-tasks) that lacks the token.
func viaGateway(ctx context.Context, cfg Settings, addr string, fn func(taskv1.TaskServiceClient) error) error {
	// fn closes over its own ctx, so the write token and session callGateway puts in the
	// outgoing metadata would be lost: the connection carries them instead.
	var fwd *mdConn
	newClient := func(cc grpc.ClientConnInterface) taskv1.TaskServiceClient {
		fwd = &mdConn{ClientConnInterface: cc}
		return taskv1.NewTaskServiceClient(fwd)
	}
	return callGateway(ctx, cfg, addr, true, "", newClient, func(c context.Context, tc taskv1.TaskServiceClient) error {
		fwd.md, _ = metadata.FromOutgoingContext(c)
		return fn(tc)
	})
}

// mdConn adds md to the outgoing metadata of every call on the connection.
type mdConn struct {
	grpc.ClientConnInterface
	md metadata.MD
}

func (m *mdConn) Invoke(ctx context.Context, method string, args, reply any, opts ...grpc.CallOption) error {
	return m.ClientConnInterface.Invoke(metadata.NewOutgoingContext(ctx, metadata.Join(m.md, outgoing(ctx))), method, args, reply, opts...)
}

func (m *mdConn) NewStream(ctx context.Context, d *grpc.StreamDesc, method string, opts ...grpc.CallOption) (grpc.ClientStream, error) {
	return m.ClientConnInterface.NewStream(metadata.NewOutgoingContext(ctx, metadata.Join(m.md, outgoing(ctx))), d, method, opts...)
}

func outgoing(ctx context.Context) metadata.MD {
	md, _ := metadata.FromOutgoingContext(ctx)
	return md
}

// gatewayConn is a client of the gateway at addr: plaintext gRPC (h2c), or TLS trusting
// certFile when the gateway serves one.
func gatewayConn(addr, certFile, writeToken string) (*grpc.ClientConn, error) {
	var creds credentials.TransportCredentials
	if certFile != "" {
		c, err := credentials.NewClientTLSFromFile(certFile, "")
		if err != nil {
			return nil, err
		}
		creds = c
	}
	return protocol.Dial(addr, creds, clientidem.DialOptions(writeToken)...)
}

// gatewayAddr is the address to call a gateway listening on listen: an unspecified host
// (all addresses) is called on loopback.
func gatewayAddr(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return listen
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// needID is the first argument, the task id.
func needID(cmd *ucli.Command, verb string) (string, error) {
	if id := cmd.Args().First(); id != "" {
		return id, nil
	}
	return "", fmt.Errorf("name the task: ahto task %s <id>", verb)
}

// parseState reads a state name such as ready; empty is unspecified when allowed.
func parseState(s string, empty bool) (taskv1.State, error) {
	if s == "" && empty {
		return taskv1.State_STATE_UNSPECIFIED, nil
	}
	v, ok := taskv1.State_value["STATE_"+strings.ToUpper(s)]
	if !ok || v == 0 {
		return 0, fmt.Errorf("state %q is not one of backlog, ready, doing, review, done, dropped", s)
	}
	return taskv1.State(v), nil
}

func parseStates(ss []string) ([]taskv1.State, error) {
	out := make([]taskv1.State, 0, len(ss))
	for _, s := range ss {
		// A state name holds no comma, so --state doing,review still works.
		for _, one := range strings.Split(s, ",") {
			v, err := parseState(strings.TrimSpace(one), false)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
	}
	return out, nil
}

func stateName(s taskv1.State) string {
	return strings.ToLower(strings.TrimPrefix(s.String(), "STATE_"))
}

func linkName(k taskv1.LinkKind) string {
	return strings.ToLower(strings.TrimPrefix(k.String(), "LINK_KIND_"))
}

// hours is an estimate as text: "-" for none.
func hours(h float64) string {
	if h == 0 {
		return "-"
	}
	return strconv.FormatFloat(h, 'f', -1, 64)
}

// printTasks prints tasks as rows; doc is the json answer.
// folderFlag scopes a list to the project bound to a folder.
func folderFlag() ucli.Flag {
	return &ucli.StringFlag{Name: "folder", Usage: "only the project bound to this folder (. is this one) and its subtree"}
}

// absFolder makes a folder flag absolute against the working folder; "" stays "".
func absFolder(f string) (string, error) {
	if f == "" {
		return "", nil
	}
	return filepath.Abs(f)
}

// printHint writes an answer's hint to stderr in text output; json carries it as a field.
func printHint(cmd *ucli.Command, hint string) {
	if hint != "" && textOutput(cmd) {
		_, _ = fmt.Fprintln(cmd.Root().ErrWriter, hint)
	}
}

// printPoints writes what a task's text still does not say to stderr, when its project
// tells or refuses (the form setting); json carries the points as a field.
func printPoints(cmd *ucli.Command, points []*taskv1.FormPoint) {
	for _, p := range points {
		printHint(cmd, fmt.Sprintf("not said yet: %s line %d: %s", p.GetField(), p.GetLine(), p.GetMessage()))
	}
}

func printTasks(cmd *ucli.Command, ts []*taskv1.Task, doc proto.Message) error {
	t := newTable(len(ts), "ID", "STATE", "HOURS", "DUE", "TITLE")
	for _, k := range ts {
		t.Add(k.GetId(), stateName(k.GetState()), hours(k.GetHours()), records.Dash(k.GetDueOn()), k.GetTitle())
	}
	return printProto(cmd, ts, doc, t)
}

// printProto is printRecords for messages: json and jsonl as the gateway's REST surface
// writes them (proto field names, enums by name), text and csv from t.
func printProto[M proto.Message](cmd *ucli.Command, recs []M, doc proto.Message, t table) error {
	if textOutput(cmd) {
		return printRecords(cmd, nil, nil, t)
	}
	opts := transcode.MarshalOptions(false)
	rows := make([]json.RawMessage, 0, len(recs))
	for _, m := range recs {
		raw, err := opts.Marshal(m)
		if err != nil {
			return err
		}
		rows = append(rows, raw)
	}
	raw, err := opts.Marshal(doc)
	if err != nil {
		return err
	}
	return printRecords(cmd, rows, json.RawMessage(raw), t)
}

// addIssueRows prints the link of a task and what this node last read of the issue.
func addIssueRows(t *table, is *taskv1.IssueRef) {
	if is == nil {
		return
	}
	t.Add("issue", fmt.Sprintf("%s#%d (%s)", is.GetRepo(), is.GetNumber(), is.GetUrl()))
	if o := is.GetObserved(); o != nil {
		t.Add("issue_state", o.GetState())
		t.Add("issue_pr", records.Dash(o.GetPr()))
		if o.GetSyncedAt() != nil {
			t.Add("issue_synced_at", o.GetSyncedAt().AsTime().Format(time.RFC3339))
		}
		t.Add("issue_error", records.Dash(o.GetLastError()))
	}
}

func taskSync() *ucli.Command {
	return &ucli.Command{
		Name:        "sync",
		Usage:       "run one pass of the issue sync now",
		Description: "Reads each task's linked GitHub issue on a repository listed in tasks.issues.repos, moves the task as the issue and its pull request moved, and mirrors a dropped or done task back. Name a task to sync only it. It makes no request while tasks.issues.repos is empty.",
		ArgsUsage:   "[id]",
		Flags:       []ucli.Flag{outputFlag()},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			return withTasks(ctx, cmd, func(tc taskv1.TaskServiceClient) error {
				out, err := tc.SyncIssues(ctx, &taskv1.SyncIssuesRequest{TaskId: cmd.Args().First()})
				if err != nil {
					return err
				}
				t := newTable(len(out.GetErrors())+1, "VISITED", "READ", "WRITTEN", "SKIPPED", "ERROR")
				t.Add(strconv.Itoa(int(out.GetVisited())), strconv.Itoa(int(out.GetRead())), strconv.Itoa(int(out.GetWritten())), strconv.Itoa(int(out.GetSkipped())), "-")
				for _, e := range out.GetErrors() {
					t.Add("", "", "", "", e)
				}
				return printProto(cmd, []*taskv1.SyncIssuesResponse{out}, out, t)
			})
		},
	}
}
