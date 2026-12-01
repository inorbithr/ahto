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

// unmarshal reads JSON into a message as protojson does, after it rewrites each enum it
// finds by name to the name enumValue resolves. A name no value fits is an error that
// lists the names, so a caller can fix it in one more call.
func unmarshal(raw []byte, m proto.Message) error {
	var v any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&v); err != nil {
		return protojson.Unmarshal(raw, m)
	}
	changed, err := fixEnums(m.ProtoReflect().Descriptor(), v)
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

// fixEnums rewrites, in place, the enum names in a decoded JSON object of message md,
// and the numbers and booleans given as values of a map of strings (mapStrings). It
// leaves alone what it does not know, so protojson says what is wrong with it.
func fixEnums(md protoreflect.MessageDescriptor, v any) (bool, error) {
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
			changed = mapStrings(fd, fv) || changed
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
				c, err := fixEnums(fd.Message(), item)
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

// mapStrings writes a number or a boolean given as a value of a map<string, string>
// as its text: {"limit": 5} is {"limit": "5"}. Callers, models most of all, write a
// built-in's args as JSON values, and the text of each is what the map holds.
func mapStrings(fd protoreflect.FieldDescriptor, v any) bool {
	obj, ok := v.(map[string]any)
	if !ok || fd.MapValue().Kind() != protoreflect.StringKind {
		return false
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
		}
	}
	return changed
}
