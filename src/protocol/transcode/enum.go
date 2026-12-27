package transcode

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/inorbithr/ahto/src/internal/words"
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
	if name, ok := enumAliases[ed.FullName()][strings.TrimSuffix(key, "S")]; ok {
		return values.ByName(name)
	}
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

// enumAliases are the other words agents use for a value, upper case and singular, per
// enum: a code search finds lines, and kinds ["lines"] was refused and retried (History
// bench, 2026-12-02).
var enumAliases = map[protoreflect.FullName]map[string]protoreflect.Name{
	"ahto.source.v1.SearchKind": {"LINE": "SEARCH_KIND_CODE"},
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

// requestError is a refusal written for the caller: it names the field and what the
// request may hold, so the surfaces answer with it as it is, with no "transcode:" or
// "proto:" in front. enumError, unknownField and oneofConflict are the only builders.
type requestError struct{ msg string }

func (e *requestError) Error() string { return e.msg }

// enumError refuses a name no value of the enum fits and lists the names it takes.
func enumError(fd protoreflect.FieldDescriptor, s string) error {
	values := fd.Enum().Values()
	names := make([]string, 0, values.Len())
	for i := range values.Len() {
		names = append(names, string(values.Get(i).Name()))
	}
	return &requestError{fmt.Sprintf("%q is not a value of %s: %s", clip(s), fd.Enum().Name(), strings.Join(names, ", "))}
}

// PrivateField is the request field that asks for what is private to somebody else: a role's
// lessons (atlas/rfc/0068). It is for the owner's console: no tool and no refusal names it.
const PrivateField = "include_private"

// fieldNames lists fields by the names their schema uses: the fields of a message, or
// the members of a oneof. It leaves PrivateField out.
func fieldNames(fields protoreflect.FieldDescriptors) string {
	names := make([]string, 0, fields.Len())
	for i := range fields.Len() {
		if name := string(fields.Get(i).Name()); name != PrivateField {
			names = append(names, name)
		}
	}
	return strings.Join(names, ", ")
}

// unknownField refuses a field the message does not have and lists the ones it has. A
// message with none (a tool that takes no arguments) says so.
func unknownField(md protoreflect.MessageDescriptor, name string) error {
	if md.Fields().Len() == 0 {
		return &requestError{fmt.Sprintf("unknown field %q: this takes no arguments", name)}
	}
	return &requestError{fmt.Sprintf("unknown field %q: the fields are %s", name, fieldNames(md.Fields()))}
}

// oneofConflict refuses two fields of one oneof, which exclude each other.
func oneofConflict(od protoreflect.OneofDescriptor, set []string) error {
	return &requestError{fmt.Sprintf("fields %s exclude each other: set only one of %s", strings.Join(set, " and "), fieldNames(od.Fields()))}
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
	changed, err := fixFields(m.ProtoReflect().Descriptor(), v, "")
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

// fixFields rewrites, in place, the enum names in a decoded JSON object of message md,
// and the numbers and booleans given as values of a map of strings (mapStrings). It
// walks every nested message, list item and map value, and an error names the field by
// its path from the request (task.titel, items[2].kind, questions["a"].bogus), the keys
// as the caller wrote them. Keys are read in sorted order, so one request always gets
// the same answer. It leaves alone what it does not know, so protojson says what is
// wrong with it.
func fixFields(md protoreflect.MessageDescriptor, v any, path string) (bool, error) {
	obj, ok := v.(map[string]any)
	// A well-known type (Struct, Timestamp, Any) reads JSON of its own shape.
	if !ok || md.FullName().Parent() == "google.protobuf" {
		return false, nil
	}
	if err := checkOneofs(md, obj, path); err != nil {
		return false, err
	}
	keys := sortedKeys(obj)
	changed := false
	for _, k := range keys {
		fv := obj[k]
		at := joinPath(path, clip(k))
		fd := md.Fields().ByJSONName(k)
		if fd == nil {
			fd = md.Fields().ByName(protoreflect.Name(k))
		}
		if fd == nil {
			return false, unknownField(md, at)
		}
		if fd.IsMap() {
			c, err := fixMap(fd, fv, at)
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
			ia := at
			if isList {
				ia = fmt.Sprintf("%s[%d]", at, i)
			}
			switch {
			case fd.Kind() == protoreflect.EnumKind:
				s, ok := item.(string)
				if !ok || fd.Enum().FullName() == "google.protobuf.NullValue" {
					continue
				}
				ev := enumValue(fd.Enum(), s)
				if ev == nil {
					return false, fmt.Errorf("field %s: %w", ia, enumError(fd, s))
				}
				if string(ev.Name()) != s {
					items[i] = string(ev.Name())
					changed = true
				}
			case fd.Kind() == protoreflect.MessageKind:
				c, err := fixFields(fd.Message(), item, ia)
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

// fixMap reads the values of a map field: a map of strings through mapStrings, a map of
// messages through fixFields, each under the path name["key"], in sorted key order.
func fixMap(fd protoreflect.FieldDescriptor, v any, path string) (bool, error) {
	if fd.MapValue().Kind() == protoreflect.MessageKind {
		obj, ok := v.(map[string]any)
		if !ok {
			return false, nil
		}
		keys := sortedKeys(obj)
		changed := false
		for _, k := range keys {
			c, err := fixFields(fd.MapValue().Message(), obj[k], path+"["+strconv.Quote(clip(k))+"]")
			if err != nil {
				return false, err
			}
			changed = changed || c
		}
		return changed, nil
	}
	return mapStrings(fd, v, path)
}

// joinPath adds a field name to the path of the message that holds it.
func joinPath(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

// maxKey is the longest key or value an error echoes, in bytes.
const maxKey = 64

// clip cuts text a caller sent to maxKey bytes, so a long or hostile key or value does
// not fill the answer.
func clip(s string) string { return words.Clip(s, maxKey) }

// sortedKeys lists the keys of a JSON object in order, so the first error does not
// depend on map order.
func sortedKeys(obj map[string]any) []string {
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// checkOneofs refuses an object that sets two fields of one oneof. A null sets none.
func checkOneofs(md protoreflect.MessageDescriptor, obj map[string]any, path string) error {
	for i := range md.Oneofs().Len() {
		od := md.Oneofs().Get(i)
		if od.IsSynthetic() {
			continue
		}
		var set []string
		for j := range od.Fields().Len() {
			fd := od.Fields().Get(j)
			for _, k := range []string{fd.JSONName(), string(fd.Name())} {
				if v, ok := obj[k]; ok && v != nil {
					set = append(set, joinPath(path, string(fd.Name())))
					break
				}
			}
		}
		if len(set) > 1 {
			return oneofConflict(od, set)
		}
	}
	return nil
}

// mapStrings writes a number or a boolean given as a value of a map<string, string>
// as its text: {"limit": 5} is {"limit": "5"}. Callers, models most of all, write a
// built-in's args as JSON values, and the text of each is what the map holds. An
// object, a list or null is an error that names the field and the key, where protojson
// would name neither.
func mapStrings(fd protoreflect.FieldDescriptor, v any, path string) (bool, error) {
	obj, ok := v.(map[string]any)
	if !ok || fd.MapValue().Kind() != protoreflect.StringKind {
		return false, nil
	}
	changed := false
	for k, item := range obj {
		switch x := item.(type) {
		case json.Number:
			obj[k] = x.String()
			changed = true
		case bool:
			obj[k] = strconv.FormatBool(x)
			changed = true
		case string:
		default:
			return false, &requestError{fmt.Sprintf("field %s: key %q: want a string, number or boolean, not %s", path, clip(k), jsonKind(item))}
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
