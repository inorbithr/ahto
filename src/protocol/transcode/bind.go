package transcode

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
)

// FromJSON builds a request message from a JSON object. Empty input is the empty
// message. A field the message does not have is an error, so a caller learns about a
// misspelt argument instead of having it dropped.
func FromJSON(md protoreflect.MessageDescriptor, raw []byte) (*dynamicpb.Message, error) {
	msg := dynamicpb.NewMessage(md)
	if len(strings.TrimSpace(string(raw))) == 0 {
		return msg, nil
	}
	if err := unmarshal(raw, msg); err != nil {
		return nil, wrap(err, "transcode: %s", md.FullName())
	}
	return msg, nil
}

// wrap adds where a decoding error came from, except to a requestError, which is
// already written for the caller and is passed on as it is.
func wrap(err error, format string, args ...any) error {
	var re *requestError
	if errors.As(err, &re) {
		return err
	}
	return fmt.Errorf(format+": %w", append(args, err)...)
}

// fieldErr says which field of a path or query could not be set. A requestError keeps its
// words and gains the field name but no "transcode:" prefix; any other error is wrapped.
func fieldErr(path string, err error) error {
	var re *requestError
	if errors.As(err, &re) {
		return &requestError{"field " + path + ": " + re.msg}
	}
	return fmt.Errorf("transcode: field %q: %w", path, err)
}

// MarshalOptions are the one set of JSON options of every answer: the field names of
// the .proto file, and with sparse false, fields at their zero value written too, so the
// shape of an answer does not depend on its values. An MCP answer is ToJSON, then pruned.
func MarshalOptions(sparse bool) protojson.MarshalOptions {
	return protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: !sparse}
}

// ToJSON writes a message as JSON with the field names of the .proto file. Fields at
// their zero value are written too, so the shape of an answer does not depend on its
// values. A short answer (ShortMark) is the exception: the fields it leaves out must not
// come back as zero values.
func ToJSON(m proto.Message) ([]byte, error) {
	r := m.ProtoReflect()
	mark := ShortMark(r.Descriptor())
	raw, err := MarshalOptions(mark != nil && r.Get(mark).Bool()).Marshal(m)
	if err != nil {
		return nil, err
	}
	// protojson varies its whitespace on purpose; compact makes the output stable.
	var out bytes.Buffer
	if err := json.Compact(&out, raw); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// ShortMark is the field by which an answer says it is short, bool "short", or nil.
func ShortMark(d protoreflect.MessageDescriptor) protoreflect.FieldDescriptor {
	if fd := d.Fields().ByName("short"); fd != nil && fd.Kind() == protoreflect.BoolKind && !fd.IsList() {
		return fd
	}
	return nil
}

// Bind builds the request message of a REST call: the body first, then the query
// string, then the path variables, so the path always wins.
func Bind(md protoreflect.MessageDescriptor, b Binding, vars map[string]string, query url.Values, body []byte) (*dynamicpb.Message, error) {
	msg := dynamicpb.NewMessage(md)
	hasBody := len(strings.TrimSpace(string(body))) > 0
	switch {
	case b.Body == "*":
		if hasBody {
			if err := unmarshal(body, msg); err != nil {
				return nil, wrap(err, "transcode: body")
			}
		}
	case b.Body != "" && hasBody:
		fd := md.Fields().ByName(protoreflect.Name(b.Body))
		if fd == nil || fd.Message() == nil || fd.IsList() || fd.IsMap() {
			return nil, fmt.Errorf("transcode: body field %q of %s must be a message", b.Body, md.FullName())
		}
		if err := unmarshal(body, msg.Mutable(fd).Message().Interface()); err != nil {
			return nil, wrap(err, "transcode: body")
		}
	}
	if b.Body != "*" {
		for key, values := range query {
			if err := setField(msg, key, values); err != nil {
				return nil, err
			}
		}
	}
	for field, value := range vars {
		if err := setField(msg, field, []string{value}); err != nil {
			return nil, err
		}
	}
	return msg, nil
}

// scalarJSON are the well-known messages a query or a path sets from text.
var scalarJSON = map[protoreflect.FullName]bool{
	"google.protobuf.Timestamp": true, "google.protobuf.Duration": true, "google.protobuf.FieldMask": true,
}

// setField sets the field at a dotted path ("page_size", "filter.owner") from text.
func setField(msg protoreflect.Message, path string, values []string) error {
	parts := strings.Split(path, ".")
	for i, name := range parts {
		fields := msg.Descriptor().Fields()
		fd := fields.ByName(protoreflect.Name(name))
		if fd == nil {
			fd = fields.ByJSONName(name)
		}
		if fd == nil {
			return unknownField(msg.Descriptor(), clip(name))
		}
		if i < len(parts)-1 {
			if fd.Message() == nil || fd.IsList() || fd.IsMap() {
				return fmt.Errorf("transcode: field %q is not a message", strings.Join(parts[:i+1], "."))
			}
			msg = msg.Mutable(fd).Message()
			continue
		}
		if fd.Message() != nil && !fd.IsMap() && !fd.IsList() && scalarJSON[fd.Message().FullName()] && len(values) > 0 {
			// A well-known type whose JSON is a string, as grpc-gateway reads it from a query:
			// a time in RFC 3339 or a duration such as "1.5s".
			if err := protojson.Unmarshal([]byte(strconv.Quote(values[len(values)-1])), msg.Mutable(fd).Message().Interface()); err != nil {
				return fieldErr(path, err)
			}
			return nil
		}
		if fd.IsMap() || fd.Message() != nil {
			return fmt.Errorf("transcode: field %q cannot be set from a path or a query", path)
		}
		if fd.IsList() {
			list := msg.Mutable(fd).List()
			for _, v := range values {
				pv, err := parseScalar(fd, v)
				if err != nil {
					return fieldErr(path, err)
				}
				list.Append(pv)
			}
			return nil
		}
		if len(values) == 0 {
			return nil
		}
		pv, err := parseScalar(fd, values[len(values)-1])
		if err != nil {
			return fieldErr(path, err)
		}
		msg.Set(fd, pv)
	}
	return nil
}

func parseScalar(fd protoreflect.FieldDescriptor, s string) (protoreflect.Value, error) {
	switch fd.Kind() {
	case protoreflect.StringKind:
		return protoreflect.ValueOfString(s), nil
	case protoreflect.BoolKind:
		v, err := strconv.ParseBool(s)
		return protoreflect.ValueOfBool(v), err
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		v, err := strconv.ParseInt(s, 10, 32)
		return protoreflect.ValueOfInt32(int32(v)), err
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		v, err := strconv.ParseInt(s, 10, 64)
		return protoreflect.ValueOfInt64(v), err
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		v, err := strconv.ParseUint(s, 10, 32)
		return protoreflect.ValueOfUint32(uint32(v)), err
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		v, err := strconv.ParseUint(s, 10, 64)
		return protoreflect.ValueOfUint64(v), err
	case protoreflect.FloatKind:
		v, err := strconv.ParseFloat(s, 32)
		return protoreflect.ValueOfFloat32(float32(v)), err
	case protoreflect.DoubleKind:
		v, err := strconv.ParseFloat(s, 64)
		return protoreflect.ValueOfFloat64(v), err
	case protoreflect.BytesKind:
		v, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			v, err = base64.URLEncoding.DecodeString(s)
		}
		return protoreflect.ValueOfBytes(v), err
	case protoreflect.EnumKind:
		if ev := enumValue(fd.Enum(), s); ev != nil {
			return protoreflect.ValueOfEnum(ev.Number()), nil
		}
		n, err := strconv.ParseInt(s, 10, 32)
		if err != nil {
			return protoreflect.Value{}, enumError(fd, s)
		}
		return protoreflect.ValueOfEnum(protoreflect.EnumNumber(n)), nil
	}
	return protoreflect.Value{}, fmt.Errorf("kind %s is not supported here", fd.Kind())
}
