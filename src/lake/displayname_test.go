package lake

import "testing"

// A local repository whose key ends in its git directory is shown by the folder's name.
func TestDisplayNameGitDirectory(t *testing.T) {
	for key, want := range map[string]string{
		"file:/repos/probe/.git": "probe", "file:/repos/probe": "probe", "file:/repos/probe.git": "probe",
	} {
		if got := DisplayName(key, key); got != want {
			t.Errorf("DisplayName(%q) = %q, want %q", key, got, want)
		}
	}
}
