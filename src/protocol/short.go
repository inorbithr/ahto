package protocol

import (
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// A short answer (atlas/rfc/0020): a request has a field "view" whose enum has a value ending in
// _SHORT, and the answer keeps of each message named in shortKeeps only these fields. An agent's
// call that leaves view unset asks for it (mcpDefaults). Another service joins by the same
// two names and a line here.
var shortKeeps = map[protoreflect.FullName][]protoreflect.Name{
	"ahto.task.v1.Task": {"id", "parent_id", "title", "state", "due_on", "assignee", "waits_for", "deleted"},
}

// shortValue is req's view field and the number that asks for a short answer; a nil field when
// req has none.
func shortValue(req protoreflect.Message) (protoreflect.FieldDescriptor, protoreflect.EnumNumber) {
	fd := req.Descriptor().Fields().ByName("view")
	if fd == nil || fd.Kind() != protoreflect.EnumKind {
		return nil, 0
	}
	for v, i := fd.Enum().Values(), 0; i < v.Len(); i++ {
		if strings.HasSuffix(string(v.Get(i).Name()), "_SHORT") {
			return fd, v.Get(i).Number()
		}
	}
	return nil, 0
}

// asksShort says whether req asks for a short answer.
func asksShort(req proto.Message) bool {
	if req == nil {
		return false
	}
	m := req.ProtoReflect()
	fd, short := shortValue(m)
	return fd != nil && m.Get(fd).Enum() == short
}

// shorten cuts an answer to its short form and marks it in its field "short". It runs after
// Identity.Redact, which judges a task by fields the short form leaves out. An answer about one
// task (a field "task", as a write gives) keeps its version: the next write passes it as
// expected_version.
func shorten(answer proto.Message) {
	m := answer.ProtoReflect()
	if fd := transcode.ShortMark(m.Descriptor()); fd != nil {
		m.Set(fd, protoreflect.ValueOfBool(true))
	}
	fields := m.Descriptor().Fields()
	one := fields.ByName("task")
	if one == nil || one.Message() == nil || one.IsList() || !m.Has(one) {
		cut(m)
		return
	}
	task := m.Mutable(one).Message()
	version := task.Descriptor().Fields().ByName("version")
	if version == nil || !task.Has(version) {
		cut(m)
		return
	}
	v := task.Get(version)
	cut(m)
	task.Set(version, v)
}

func cut(m protoreflect.Message) {
	keep, named := shortKeeps[m.Descriptor().FullName()]
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case named:
			if !slices.Contains(keep, fd.Name()) {
				m.Clear(fd)
			}
		case fd.Message() == nil || fd.IsMap():
		case fd.IsList():
			for l, i := v.List(), 0; i < l.Len(); i++ {
				cut(l.Get(i).Message())
			}
		default:
			cut(v.Message())
		}
		return true
	})
}
