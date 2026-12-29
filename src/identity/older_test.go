package identity

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// TestOlderProgramsReadAnswers: the programs up to 0.2.17 refuse an answer with a field they do
// not know, and the gateway writes a field also when it is empty. So a field added to an answer
// they read is optional and set only for who asks for it. testdata/v0.2.12.binpb is the format of
// the oldest release that is kept working (buf build --path ahto/identity --path ahto/p2p --exclude-source-info).
func TestOlderProgramsReadAnswers(t *testing.T) {
	raw, err := os.ReadFile("testdata/v0.2.12.binpb")
	if err != nil {
		t.Fatal(err)
	}
	var set descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(raw, &set); err != nil {
		t.Fatal(err)
	}
	old, err := protodesc.NewFiles(&set)
	if err != nil {
		t.Fatal(err)
	}
	// What programs read with callBody and CallJSON.
	for _, m := range []proto.Message{
		&identityv1.AcceptInviteResponse{}, &identityv1.AddCredentialResponse{}, &identityv1.AdmitWorkloadResponse{}, &identityv1.CancelQuorumRequestResponse{},
		&identityv1.CheckpointLogResponse{}, &identityv1.CreateInviteResponse{}, &identityv1.CreateOneTimeCodeResponse{},
		&identityv1.CreateSignInChallengeResponse{}, &identityv1.GetSessionResponse{}, &identityv1.ListGuardiansResponse{},
		&identityv1.RekeyCAResponse{}, &identityv1.RevokeSessionResponse{}, &identityv1.SetGuardiansResponse{},
		&identityv1.SignInRules{}, &identityv1.SignOutResponse{}, &identityv1.SignQuorumRequestResponse{},
		&identityv1.StartRecoveryRehearsalResponse{}, &identityv1.VerifySignInResponse{},
		&p2pv1.GetMemberAtResponse{}, &p2pv1.ListNetworksResponse{},
	} {
		name := m.ProtoReflect().Descriptor().FullName()
		if err := olderReads(old, m); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Known: Network.running is new since 0.2.14 and always set, the app reads it. Of the programs
	// only `ahto node stats verify` of 0.2.12 and 0.2.13 meets it, and says "not checked".
	running := true
	err = olderReads(old, &p2pv1.ListNetworksResponse{Networks: []*p2pv1.Network{{Running: &running}}})
	if err == nil || !strings.Contains(err.Error(), `"running"`) {
		t.Errorf("the networks with running: %v, want that field refused", err)
	}
	page := "x"
	if err := olderReads(old, &identityv1.VerifySignInResponse{Session: &identityv1.Session{PageSecret: &page}}); err == nil {
		t.Error("the older program took a field it does not have, so this test shows nothing")
	}
}

// TestProgramReadsNewerAnswer: a program goes on with an answer of a newer gateway.
func TestProgramReadsNewerAnswer(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"session":{"id":"s","from_next_year":{"a":[1]}},"from_next_year":true}`))
	}))
	defer gateway.Close()
	var out identityv1.VerifySignInResponse
	if _, err := CallJSON(t.Context(), http.MethodGet, gateway.URL, "", nil, &out); err != nil || out.GetSession().GetId() != "s" {
		t.Errorf("session %q, %v", out.GetSession().GetId(), err)
	}
}

// olderReads writes m as the gateway does, with one empty message in each message field, and
// reads it as a program of the format old does.
func olderReads(old interface {
	FindDescriptorByName(protoreflect.FullName) (protoreflect.Descriptor, error)
}, m proto.Message) error {
	fill(m.ProtoReflect(), 4)
	d, err := old.FindDescriptorByName(m.ProtoReflect().Descriptor().FullName())
	if err != nil {
		return nil //nolint:nilerr // newer than the program, which does not ask for it
	}
	b, err := transcode.MarshalOptions(false).Marshal(m)
	if err != nil {
		return err
	}
	md, ok := d.(protoreflect.MessageDescriptor)
	if !ok {
		return fmt.Errorf("%s is not a message", d.FullName())
	}
	return protojson.Unmarshal(b, dynamicpb.NewMessage(md))
}

// fill sets the unset message fields of m, depth levels deep, so their fields are written too.
func fill(m protoreflect.Message, depth int) {
	if depth == 0 {
		return
	}
	fields := m.Descriptor().Fields()
	for i := range fields.Len() {
		f := fields.Get(i)
		if f.Message() == nil || f.IsMap() || f.ContainingOneof() != nil || f.Message().FullName().Parent() == "google.protobuf" {
			continue
		}
		if f.IsList() {
			fill(m.Mutable(f).List().AppendMutable().Message(), depth-1)
		} else {
			fill(m.Mutable(f).Message(), depth-1)
		}
	}
}
