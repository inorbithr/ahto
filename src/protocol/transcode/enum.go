package transcode

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// enumValue finds the value of an enum a caller named. The exact name comes first; then,
// ignoring case and "-" or " " for "_", the name with or without the prefix every value
// shares (SEARCH_KIND_), singular or plural: "commits", "Commit" and "search_kind_commit"
// are all SEARCH_KIND_COMMIT. A name that fits more than one value fits none. Agents
// write enums the way they say them, and each name refused cost them a turn (History
// bench, 2026-11-30: kinds ["commits"] was refused and retried).
func enumValue(ed protoreflect.EnumDescriptor, s string) protoreflect.EnumValueDescriptor {
	values := ed.Values()
	if ev := values.ByName(protoreflect.Name(s)); ev != nil {
		return ev
	}
	key := strings.NewReplacer("-", "_", " ", "_").Replace(strings.ToUpper(strings.TrimSpace(s)))
	if key == "" {
		return nil
	}
	prefix := sharedPrefix(values)
	var found protoreflect.EnumValueDescriptor
	for i := range values.Len() {
		ev := values.Get(i)
		name := string(ev.Name())
		short := strings.TrimPrefix(name, prefix)
		for _, n := range []string{name, short} {
			if key == n || key == n+"S" || key == n+"ES" || key+"S" == n {
				if found != nil && found != ev {
					return nil
				}
				found = ev
			}
		}
	}
	return found
}

// sharedPrefix is the longest prefix ending in "_" that every value name of an enum has.
func sharedPrefix(values protoreflect.EnumValueDescriptors) string {
	if values.Len() < 2 {
		return ""
	}
	prefix := string(values.Get(0).Name())
	for i := 1; i < values.Len(); i++ {
		name := string(values.Get(i).Name())
		for !strings.HasPrefix(name, prefix) {
			prefix = prefix[:len(prefix)-1]
		}
	}
	if i := strings.LastIndexByte(prefix, '_'); i >= 0 {
		return prefix[:i+1]
	}
	return ""
}

// enumNames lists the names an enum takes, for an error.
func enumNames(ed protoreflect.EnumDescriptor) string {
	values := ed.Values()
	names := make([]string, 0, values.Len())
	for i := range values.Len() {
		names = append(names, string(values.Get(i).Name()))
	}
	return strings.Join(names, ", ")
}

// unmarshal reads JSON into a message as protojson does, after fixFields rewrites what
// callers write loosely: each enum by name to the name enumValue resolves, and each
// number or boolean in a map of strings to its text. A name no value fits is an error
// that lists the names, so a caller can fix it in one more call. Every JSON surface
// (REST, MCP, JSON-RPC, GraphQL, WebSocket, MQTT) reads its request here.
func unmarshal(raw []byte, m proto.Message) error {
	var v any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&v); err != nil {
		return protojson.Unmarshal(raw, m)
	}
	changed, err := fixFields(m.ProtoReflect().Descriptor(), v)
	if err != nil {
		return err
	}
	if changed {
		if raw, err = json.Marshal(v); err != nil {
			return err
		}
	}
	return protojson.Unmarshal(raw, m)
}

// fixFields rewrites, in place, a decoded JSON object of message md: the enum names, and
// the values of a map of strings (see stringMap). It leaves alone what it does not know,
// so protojson says what is wrong with it.
func fixFields(md protoreflect.MessageDescriptor, v any) (bool, error) {
	obj, ok := v.(map[string]any)
	if !ok {
		return false, nil
	}
	changed := false
	for k, fv := range obj {
		fd := md.Fields().ByJSONName(k)
		if fd == nil {
			fd = md.Fields().ByName(protoreflect.Name(k))
		}
		if fd == nil {
			continue
		}
		if fd.IsMap() {
			c, err := stringMap(fd, fv)
			if err != nil {
				return false, err
			}
			changed = changed || c
			continue
		}
		items := []any{fv}
		list, isList := fv.([]any)
		if isList {
			items = list
		}
		for i, item := range items {
			switch {
			case fd.Kind() == protoreflect.EnumKind:
				s, ok := item.(string)
				if !ok || fd.Enum().FullName() == "google.protobuf.NullValue" {
					continue
				}
				ev := enumValue(fd.Enum(), s)
				if ev == nil {
					return false, fmt.Errorf("field %s: %q is not a value of %s: %s", fd.Name(), s, fd.Enum().Name(), enumNames(fd.Enum()))
				}
				if string(ev.Name()) != s {
					items[i] = string(ev.Name())
					changed = true
				}
			case fd.Kind() == protoreflect.MessageKind:
				c, err := fixFields(fd.Message(), item)
				if err != nil {
					return false, err
				}
				changed = changed || c
			}
		}
		if !isList && changed {
			obj[k] = items[0]
		}
	}
	return changed, nil
}

// stringMap turns each number or boolean value of a map<string, string> field into its
// text: {"limit": 5} is {"limit": "5"} and {"all": true} is {"all": "true"}, the number
// as the caller wrote it. Agents send a function's arguments with the JSON types they
// mean, and protojson refuses all but strings (local gateway, 2026-12-01: function_call
// with args {"limit":5} was refused). An object, a list or null is an error that names
// the key. Any other map, and a value that is not an object, is left to protojson.
func stringMap(fd protoreflect.FieldDescriptor, v any) (bool, error) {
	obj, ok := v.(map[string]any)
	if !ok || fd.MapValue().Kind() != protoreflect.StringKind {
		return false, nil
	}
	changed := false
	for k, item := range obj {
		switch x := item.(type) {
		case string:
		case json.Number:
			obj[k] = x.String()
			changed = true
		case bool:
			obj[k] = strconv.FormatBool(x)
			changed = true
		default:
			return false, fmt.Errorf("field %s: key %q: want a string, number or boolean, not %s", fd.Name(), k, jsonKind(item))
		}
	}
	return changed, nil
}

// jsonKind names the JSON type of a decoded value, for an error.
func jsonKind(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case map[string]any:
		return "an object"
	case []any:
		return "a list"
	}
	return fmt.Sprintf("%T", v)
}
