package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/sandbox"
)

// `ahto sandbox probe` prints the probe as a table and, with -o json, as the report the
// gateway answers: kernel, items with a status and a reason, firecracker always named.
func TestSandboxProbeCommand(t *testing.T) {
	var out bytes.Buffer
	root := &ucli.Command{Name: "ahto", Writer: &out, Commands: []*ucli.Command{SandboxCommand()}}
	if err := root.Run(t.Context(), []string{"ahto", "sandbox", "probe", "-o", "json"}); err != nil {
		t.Fatal(err)
	}
	var got sandbox.Report
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	if got.OS == "" || got.Kernel == "" && got.OS != "windows" {
		t.Errorf("report %+v", got)
	}
	if fc, ok := got.Item(sandbox.ItemFirecracker); !ok || fc.Reason == "" {
		t.Errorf("firecracker item %+v in %s", fc, out.String())
	}
	out.Reset()
	if err := root.Run(t.Context(), []string{"ahto", "sandbox", "probe"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "kernel") || !strings.Contains(out.String(), "firecracker") {
		t.Errorf("text: %s", out.String())
	}
}
