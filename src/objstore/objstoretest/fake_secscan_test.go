package objstoretest_test

import (
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/objstore/objstoretest"
	"github.com/inorbithr/ahto/src/secscan"
)

// The package doc promises no real credential is ever involved, so the fixture must read as a
// fixture to the scanner too: a markerless value makes secscan flag the fake as a leak. This
// pins the convention — if the Secret ever drops its stand-in marker, Scan flags it and this
// fails. (fake.go:9's md5 is a KindDangerous call, listed-not-graded, and is not a leak.)
func TestFixtureSecretIsDismissed(t *testing.T) {
	src := "package x\n\nconst s = \"" + objstoretest.Secret + "\"\n"
	for _, h := range secscan.Scan("fixture.go", []byte(src)) {
		if h.Kind == secscan.KindSecret {
			t.Fatalf("Scan flags the fake fixture Secret %q as a %s leak; give it a stand-in marker",
				objstoretest.Secret, h.RuleID)
		}
	}
	if !strings.Contains(objstoretest.Secret, "fake") {
		t.Errorf("Secret %q should name itself a fake", objstoretest.Secret)
	}
}
