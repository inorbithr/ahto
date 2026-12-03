package transcode

import (
	"slices"
	"strings"

	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Schema returns the JSON Schema (draft 2020-12) of a message as protobuf JSON reads
// it, with the field names of the .proto file and the field comments as descriptions.
// A field marked [(google.api.field_behavior) = REQUIRED] is in "required". The top
// level is always an object, which is what an MCP tool input must be.
func Schema(md protoreflect.MessageDescriptor) map[string]any {
	return object(md, &state{open: map[protoreflect.FullName]bool{}})
}

// OutputSchema is the schema of an answer: the message as protobuf JSON writes it. It
// is loose on purpose, since the surfaces prune empty fields and add paging members:
// nothing is "required", no object is closed, a 64-bit integer may be a number or a
// string, and an enum is one of its full names.
func OutputSchema(md protoreflect.MessageDescriptor) map[string]any {
	return object(md, &state{open: map[protoreflect.FullName]bool{}, out: true})
}

// state is a walk over a message: the messages it is inside, and whether it writes
// the schema of an answer (out) instead of that of a request.
type state struct {
	open map[protoreflect.FullName]bool
	out  bool
}

func object(md protoreflect.MessageDescriptor, st *state) map[string]any {
	// A message that contains itself would never end; the inner one is left open.
	if st.open[md.FullName()] {
		return map[string]any{"type": "object"}
	}
	st.open[md.FullName()] = true
	defer delete(st.open, md.FullName())

	props := map[string]any{}
	var required []any
	fields := md.Fields()
	for i := range fields.Len() {
		fd := fields.Get(i)
		s := field(fd, st)
		// The comment comes first; a format the type adds (a Duration's) follows it.
		if c := Comment(fd); c != "" && !st.out {
			if d, ok := s["description"].(string); ok && d != "" {
				c += " " + d
			}
			s["description"] = c
		}
		props[string(fd.Name())] = s
		if Required(fd) {
			required = append(required, string(fd.Name()))
		}
	}
	out := map[string]any{"type": "object", "properties": props}
	if !st.out {
		out["additionalProperties"] = false
	}
	if len(required) > 0 && !st.out {
		out["required"] = required
	}
	return out
}

// Required says the field is marked [(google.api.field_behavior) = REQUIRED].
func Required(fd protoreflect.FieldDescriptor) bool {
	opts := fd.Options()
	if opts == nil || !proto.HasExtension(opts, annotations.E_FieldBehavior) {
		return false
	}
	b, _ := proto.GetExtension(opts, annotations.E_FieldBehavior).([]annotations.FieldBehavior)
	return slices.Contains(b, annotations.FieldBehavior_REQUIRED)
}

func field(fd protoreflect.FieldDescriptor, st *state) map[string]any {
	switch {
	case fd.IsMap():
		v := single(fd.MapValue(), st)
		if fd.MapValue().Kind() == protoreflect.StringKind {
			// A request reads a number or a boolean as the text of a map<string, string>
			// value (mapStrings), so the schema says so; an object, a list and null stay refused.
			v = map[string]any{"type": []any{"string", "number", "boolean"}}
		}
		return map[string]any{"type": "object", "additionalProperties": v}
	case fd.IsList():
		return map[string]any{"type": "array", "items": single(fd, st)}
	}
	return single(fd, st)
}

func single(fd protoreflect.FieldDescriptor, st *state) map[string]any {
	switch fd.Kind() {
	case protoreflect.BoolKind:
		return map[string]any{"type": "boolean"}
	case protoreflect.StringKind:
		return map[string]any{"type": "string"}
	case protoreflect.BytesKind:
		return map[string]any{"type": "string", "contentEncoding": "base64"}
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		if st.out {
			return map[string]any{"type": []any{"number", "string"}} // "NaN" and "Infinity" are strings
		}
		return map[string]any{"type": "number"}
	case protoreflect.EnumKind:
		values := fd.Enum().Values()
		names := make([]any, 0, 2*values.Len())
		for i := range values.Len() {
			names = append(names, string(values.Get(i).Name()))
		}
		if !st.out {
			// A request also takes the short name (enumValue): "doing" for TASK_STATE_DOING.
			// Only a lower-case one is listed; the others it reads are spelled in the
			// refusal.
			if prefix := sharedPrefix(values); prefix != "" {
				for i := range values.Len() {
					names = append(names, strings.ToLower(strings.TrimPrefix(string(values.Get(i).Name()), prefix)))
				}
			}
		}
		return map[string]any{"type": "string", "enum": names}
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return message(fd.Message(), st)
	}
	// Every integer kind. Protobuf JSON reads a 64-bit integer from a number or a string,
	// and writes it as a string.
	if st.out && slices.Contains([]protoreflect.Kind{protoreflect.Int64Kind, protoreflect.Uint64Kind,
		protoreflect.Sint64Kind, protoreflect.Fixed64Kind, protoreflect.Sfixed64Kind}, fd.Kind()) {
		return map[string]any{"type": []any{"integer", "string"}}
	}
	return map[string]any{"type": "integer"}
}

// message handles the well-known types, whose JSON form is not an object of their fields.
func message(md protoreflect.MessageDescriptor, st *state) map[string]any {
	switch md.FullName() {
	case "google.protobuf.Timestamp":
		return map[string]any{"type": "string", "format": "date-time"}
	case "google.protobuf.Duration":
		return map[string]any{"type": "string", "pattern": `^-?[0-9]+(\.[0-9]{1,9})?s$`,
			"description": `A duration: seconds with an "s" suffix, for example "30s" or "1.5s".`}
	case "google.protobuf.FieldMask":
		return map[string]any{"type": "string"}
	case "google.protobuf.Struct", "google.protobuf.Any":
		return map[string]any{"type": "object"}
	case "google.protobuf.Value":
		return map[string]any{}
	case "google.protobuf.ListValue":
		return map[string]any{"type": "array"}
	case "google.protobuf.Empty":
		return map[string]any{"type": "object"}
	case "google.protobuf.BoolValue", "google.protobuf.StringValue", "google.protobuf.BytesValue",
		"google.protobuf.Int32Value", "google.protobuf.Int64Value", "google.protobuf.UInt32Value",
		"google.protobuf.UInt64Value", "google.protobuf.FloatValue", "google.protobuf.DoubleValue":
		return single(md.Fields().ByName("value"), st)
	}
	return object(md, st)
}
