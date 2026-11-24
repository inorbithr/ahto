package pb

import (
	"testing"

	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func TestEmbeddedDescriptors(t *testing.T) {
	files, err := Files()
	if err != nil {
		t.Fatal(err)
	}
	d, err := files.FindDescriptorByName("ahto.base.v1.BaseService")
	if err != nil {
		t.Fatal(err)
	}
	methods := d.(protoreflect.ServiceDescriptor).Methods()
	if methods.Len() != 5 {
		t.Fatalf("methods: %d, want 5", methods.Len())
	}
	for i := range methods.Len() {
		m := methods.Get(i)
		if !proto.HasExtension(m.Options(), annotations.E_Http) {
			t.Errorf("%s has no google.api.http rule", m.Name())
		}
		if m.ParentFile().SourceLocations().ByDescriptor(m).LeadingComments == "" {
			t.Errorf("%s has no comment; the descriptor set lost its source info", m.Name())
		}
	}
	if _, err := ParseFiles([]byte("not a descriptor set")); err == nil {
		t.Error("ParseFiles took garbage")
	}
}
