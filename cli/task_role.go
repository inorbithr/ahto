package cli

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"
	"google.golang.org/protobuf/proto"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/records"
)

// taskRole is `ahto task role`: the role of a project that one long-running agent session
// holds with a lease, and the handoff log it keeps for the next holder (atlas/rfc/0056,
// the section of 2026-12-18).
func taskRole() *ucli.Command {
	return &ucli.Command{
		Name:        "role",
		Usage:       "hold a role of a project with a lease, and keep its handoff log",
		Description: "A role (for example the lead of a project) has at most one holder. Claim it with your session id, renew by claiming again at least every 30 seconds (the lease holds 120), note decisions and open approvals as you go, and read the log with show. A claim while another session's lease is live is refused; takeover is for the owner.",
		Commands:    []*ucli.Command{roleShow(), roleClaim(), roleRelease(), roleTakeover(), roleNote()},
	}
}

func roleArgs(cmd *ucli.Command, verb string) (project, name string, err error) {
	project, name = cmd.Args().Get(0), cmd.Args().Get(1)
	if project == "" || name == "" {
		return "", "", fmt.Errorf("name the project and the role: ahto task role %s <project> <name>", verb)
	}
	return project, name, nil
}

func sessionFlag() ucli.Flag {
	return &ucli.StringFlag{Name: "session", Usage: "the agent's session id", Required: true}
}

func holderFlags() []ucli.Flag {
	return []ucli.Flag{
		sessionFlag(),
		&ucli.StringFlag{Name: "name", Usage: "how people read the session, such as the tab's name"},
		&ucli.StringFlag{Name: "node", Usage: "the machine the session runs on"},
		&ucli.StringFlag{Name: "pane", Usage: "the pane of a terminal app the session sits in"},
	}
}

func claimOf(cmd *ucli.Command, verb string) (*taskv1.ClaimRoleRequest, error) {
	project, name, err := roleArgs(cmd, verb)
	if err != nil {
		return nil, err
	}
	return &taskv1.ClaimRoleRequest{Project: project, Name: name, Session: cmd.String("session"),
		HolderName: cmd.String("name"), Node: cmd.String("node"), Pane: cmd.String("pane")}, nil
}

func roleShow() *ucli.Command {
	return &ucli.Command{
		Name:      "show",
		Usage:     "read a role: who holds it, until when, and the handoff log",
		ArgsUsage: "<project> <name>",
		Flags:     []ucli.Flag{outputFlag()},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			project, name, err := roleArgs(cmd, "show")
			if err != nil {
				return err
			}
			return withTasks(ctx, cmd, func(tc taskv1.TaskServiceClient) error {
				out, err := tc.GetRole(ctx, &taskv1.GetRoleRequest{Project: project, Name: name})
				if err != nil {
					return err
				}
				return printRole(cmd, out.GetRole(), out, out.GetSummary())
			})
		},
	}
}

func roleClaim() *ucli.Command {
	return &ucli.Command{
		Name:        "claim",
		Usage:       "take a role, or renew your lease on it",
		Description: "Refused while another session's lease is live: the answer says who holds it and when it was last alive. After the lease ran out the claim takes the role. Run it again at least every 30 seconds to keep the role.",
		ArgsUsage:   "<project> <name>",
		Flags:       append(holderFlags(), outputFlag()),
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			req, err := claimOf(cmd, "claim")
			if err != nil {
				return err
			}
			return withTasks(ctx, cmd, func(tc taskv1.TaskServiceClient) error {
				out, err := tc.ClaimRole(ctx, req)
				if err != nil {
					return err
				}
				how := "claimed"
				switch {
				case out.GetRenewed():
					how = "renewed"
				case out.GetTookOver():
					how = "taken after the lease ran out"
				}
				return printRole(cmd, out.GetRole(), out, how)
			})
		},
	}
}

func roleRelease() *ucli.Command {
	return &ucli.Command{
		Name:      "release",
		Usage:     "give a role up",
		ArgsUsage: "<project> <name>",
		Flags:     []ucli.Flag{sessionFlag(), outputFlag()},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			project, name, err := roleArgs(cmd, "release")
			if err != nil {
				return err
			}
			return withTasks(ctx, cmd, func(tc taskv1.TaskServiceClient) error {
				out, err := tc.ReleaseRole(ctx, &taskv1.ReleaseRoleRequest{Project: project, Name: name, Session: cmd.String("session")})
				if err != nil {
					return err
				}
				return printRole(cmd, out.GetRole(), out, "released")
			})
		},
	}
}

func roleTakeover() *ucli.Command {
	return &ucli.Command{
		Name:        "takeover",
		Usage:       "take a role from a holder whose lease is live (owner only)",
		Description: "Needs the admin grant. The reason, who did it and who lost the role are kept in the log.",
		ArgsUsage:   "<project> <name>",
		Flags:       append(holderFlags(), &ucli.StringFlag{Name: "reason", Usage: "why the role is taken", Required: true}, outputFlag()),
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			claim, err := claimOf(cmd, "takeover")
			if err != nil {
				return err
			}
			return withTasks(ctx, cmd, func(tc taskv1.TaskServiceClient) error {
				out, err := tc.TakeOverRole(ctx, &taskv1.TakeOverRoleRequest{Claim: claim, Reason: cmd.String("reason")})
				if err != nil {
					return err
				}
				how := "taken over"
				if f := out.GetFromSession(); f != "" {
					how += " from session " + f
				}
				return printRole(cmd, out.GetRole(), out, how)
			})
		},
	}
}

func roleNote() *ucli.Command {
	return &ucli.Command{
		Name:  "note",
		Usage: "add one line to the handoff log (the holder only)",
		Description: "Kinds: objective, decision, done, pending, constraint, note, link, monitor, worker, drop (drop removes the entry with --key). " +
			"The text is cut at 400 characters and anything that looks like a secret is masked. " +
			"--ref is kind:ref (commit, pr, task, ask, artifact, rfc, adr, test or worktree), for example --ref ask:apr_123; repeat it, at most eight.",
		ArgsUsage: "<project> <name> [text]",
		Flags: []ucli.Flag{
			sessionFlag(),
			&ucli.StringFlag{Name: "kind", Value: "note", Usage: "what the line is"},
			&ucli.StringFlag{Name: "key", Usage: "the item's id; a line with the same kind and key replaces the older (empty makes one)"},
			&ucli.StringFlag{Name: "why", Usage: "why, for a decision or a constraint"},
			&ucli.StringFlag{Name: "state", Usage: "for pending: ready, doing, blocked or done"},
			&ucli.StringFlag{Name: "blocked-on", Usage: "an approval id, a task id or a worker session"},
			&ucli.StringFlag{Name: "task", Usage: "the ahto task of a pending item"},
			&ucli.StringSliceFlag{Name: "ref", Usage: "kind:ref; repeat for more"},
			&ucli.Int64Flag{Name: "epoch", Usage: "the epoch you hold; a lower one is refused as stale"},
			outputFlag(),
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			project, name, err := roleArgs(cmd, "note")
			if err != nil {
				return err
			}
			var refs []*taskv1.RoleRef
			for _, r := range cmd.StringSlice("ref") {
				kind, ref, ok := strings.Cut(r, ":")
				if !ok || kind == "" || ref == "" {
					return fmt.Errorf("--ref %q is not kind:ref, for example ask:apr_123", r)
				}
				refs = append(refs, &taskv1.RoleRef{Kind: kind, Ref: ref})
			}
			req := &taskv1.NoteRoleRequest{Project: project, Name: name, Session: cmd.String("session"), Epoch: cmd.Int64("epoch"),
				Kind: cmd.String("kind"), Key: cmd.String("key"), Text: strings.Join(cmd.Args().Slice()[min(2, cmd.Args().Len()):], " "),
				Why: cmd.String("why"), Refs: refs, State: cmd.String("state"), BlockedOn: cmd.String("blocked-on"), TaskId: cmd.String("task")}
			return withTasks(ctx, cmd, func(tc taskv1.TaskServiceClient) error {
				out, err := tc.NoteRole(ctx, req)
				if err != nil {
					return err
				}
				t := newTable(1, "KEY", "KIND", "TEXT", "MASKED")
				e := out.GetEntry()
				t.Add(e.GetKey(), e.GetKind(), records.Dash(e.GetText()), strconv.FormatBool(out.GetMasked()))
				return printProto(cmd, []*taskv1.RoleEntry{e}, out, t)
			})
		},
	}
}

// printRole prints a role: a line for a person (what happened, who holds it), then the
// log as rows; doc is the json answer.
func printRole(cmd *ucli.Command, r *taskv1.Role, doc proto.Message, line string) error {
	if textOutput(cmd) {
		holder := "free"
		if h := r.GetHolder(); h != nil {
			holder = fmt.Sprintf("%s (session %s)", records.Dash(h.GetName()), h.GetSession())
			if r.GetLive() {
				holder += ", lease until " + r.GetLease().GetUntil().AsTime().Local().Format(time.TimeOnly)
			} else {
				holder += ", lease lapsed"
			}
		}
		_, _ = fmt.Fprintf(cmd.Root().Writer, "%s: %s; holder %s; epoch %d, hop %d\n", r.GetRole(), line, holder, r.GetLease().GetEpoch(), r.GetHop())
	}
	t := newTable(len(r.GetEntries()), "KIND", "KEY", "STATE", "TEXT", "BY")
	for _, e := range r.GetEntries() {
		t.Add(e.GetKind(), e.GetKey(), records.Dash(e.GetState()), records.Dash(e.GetText()), records.Dash(e.GetName()))
	}
	return printProto(cmd, r.GetEntries(), doc, t)
}
