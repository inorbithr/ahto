package objstore_test

import (
	"context"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/objstore"
)

func answers(res []objstore.ProbeResult) map[string]objstore.ProbeResult {
	m := map[string]objstore.ProbeResult{}
	for _, r := range res {
		m[r.Question] = r
	}
	return m
}

func TestProbeAgainstFake(t *testing.T) {
	f, c := rig(t)
	got := answers(objstore.Probe(context.Background(), c, "objects/"))
	for q, want := range map[string]string{
		objstore.QuestionListChecksum: "yes", objstore.QuestionIfNoneMatch: "yes",
		objstore.QuestionCompleteFail: "yes", objstore.QuestionCleanup: "yes",
	} {
		if got[q].Answer != want {
			t.Errorf("%s = %s (%s), want %s", q, got[q].Answer, got[q].Detail, want)
		}
	}
	if !strings.Contains(got[objstore.QuestionCompleteFail].Detail, "InvalidPart") {
		t.Errorf("complete detail = %q, want the InvalidPart code", got[objstore.QuestionCompleteFail].Detail)
	}
	for _, name := range []string{"list", "exists", "fail"} {
		all, _ := f.Keys()
		for _, k := range all {
			if strings.HasSuffix(k, "/"+name) {
				t.Errorf("probe left %s", k)
			}
		}
	}
}

func TestProbeSeesAServerThatLacksTheFeatures(t *testing.T) {
	f, c := rig(t)
	f.OmitListChecksums(true)
	got := answers(objstore.Probe(context.Background(), c, "objects/"))
	if a := got[objstore.QuestionListChecksum].Answer; a != "no" {
		t.Errorf("without checksums the answer = %s", a)
	}
}

func TestProbeSeesAnOverwrite(t *testing.T) {
	f, c := rig(t)
	f.IgnoreIfNoneMatch(true)
	got := answers(objstore.Probe(context.Background(), c, "objects/"))
	if a := got[objstore.QuestionIfNoneMatch].Answer; a != "no" {
		t.Errorf("a server that ignores If-None-Match: answer = %s", a)
	}
}

func TestProbeReportsKeysItCannotDelete(t *testing.T) {
	f, c := rig(t)
	f.DenyDelete(true)
	got := answers(objstore.Probe(context.Background(), c, "objects/"))
	if r := got[objstore.QuestionCleanup]; r.Answer != "no" || !strings.Contains(r.Detail, "/exists") {
		t.Errorf("cleanup = %v, want the left key named", r)
	}
}
