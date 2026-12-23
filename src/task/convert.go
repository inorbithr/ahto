package task

import (
	"strings"

	"google.golang.org/protobuf/types/known/timestamppb"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
)

// The tables keep enums as the lower-case names of the proto values without their
// prefix: STATE_DONE is done, LINK_KIND_DEPENDS_ON is depends_on.

func stateName(s taskv1.State) string {
	if s == taskv1.State_STATE_UNSPECIFIED {
		return ""
	}
	return strings.ToLower(strings.TrimPrefix(s.String(), "STATE_"))
}

func stateOf(s string) taskv1.State {
	return taskv1.State(taskv1.State_value["STATE_"+strings.ToUpper(s)])
}

func linkName(k taskv1.LinkKind) string {
	if k == taskv1.LinkKind_LINK_KIND_UNSPECIFIED {
		return ""
	}
	return strings.ToLower(strings.TrimPrefix(k.String(), "LINK_KIND_"))
}

func linkOf(s string) taskv1.LinkKind {
	return taskv1.LinkKind(taskv1.LinkKind_value["LINK_KIND_"+strings.ToUpper(s)])
}

func opName(k taskv1.OpKind) string {
	if k == taskv1.OpKind_OP_KIND_UNSPECIFIED {
		return ""
	}
	return strings.ToLower(strings.TrimPrefix(k.String(), "OP_KIND_"))
}

func opOf(s string) taskv1.OpKind {
	return taskv1.OpKind(taskv1.OpKind_value["OP_KIND_"+strings.ToUpper(s)])
}

// AgentAssignee is the prefix of an assignee that names an agent, such as agent:reviewer
// (RFC 0056). Any other assignee is a person, in any form the team uses. The prefix is
// text; ahto never matches what follows it against a harness or model name.
const AgentAssignee = "agent:"

// AssigneeKind is "agent" for an assignee that starts with AgentAssignee, "person" for any
// other, and "" for none.
func AssigneeKind(assignee string) string {
	switch {
	case assignee == "":
		return ""
	case strings.HasPrefix(assignee, AgentAssignee):
		return "agent"
	}
	return "person"
}

func (r *row) proto() *taskv1.Task {
	return &taskv1.Task{
		Id: r.ID, ParentId: r.ParentID, Rank: r.Rank, Title: r.Title, Body: r.Body,
		State: stateOf(r.State), Size: r.Size, Hours: r.Hours, StartOn: r.StartOn,
		DueOn: r.DueOn, Labels: r.Labels, Assignee: r.Assignee, AssigneeKind: AssigneeKind(r.Assignee), RepositoryId: r.RepositoryID,
		Acceptance: r.Acceptance, Evidence: r.Evidence, Pr: r.PR, Deleted: r.Deleted,
		Version: r.Version, CreatedAt: timestamppb.New(r.CreatedAt), CreatedBy: r.CreatedBy,
		UpdatedAt: timestamppb.New(r.UpdatedAt), Issue: issueRef(r.Issue), Folders: r.Folders, Form: r.Form,
	}
}

func (o *op) proto() *taskv1.Op {
	return &taskv1.Op{
		OpId: o.ID, PeerId: o.Peer, Seq: o.Seq, Hlc: o.HLC, TaskId: o.Task,
		Kind: opOf(o.Kind), Body: o.Body, Sig: o.Sig, At: timestamppb.New(hlcTime(o.HLC)), Actor: o.actor(),
		Scope: o.Scope, Network: o.Network, PrevHash: o.PrevHash,
	}
}

func opFrom(p *taskv1.Op) *op {
	return &op{ID: p.GetOpId(), Peer: p.GetPeerId(), Seq: p.GetSeq(), HLC: p.GetHlc(),
		Task: p.GetTaskId(), Kind: opName(p.GetKind()), Body: p.GetBody(), Sig: p.GetSig(),
		Scope: p.GetScope(), Network: p.GetNetwork(), PrevHash: p.GetPrevHash()}
}
