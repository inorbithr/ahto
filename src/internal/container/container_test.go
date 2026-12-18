package container

import "testing"

func TestDetect(t *testing.T) {
	has := func(files ...string) func(string) bool {
		return func(p string) bool {
			for _, f := range files {
				if f == p {
					return true
				}
			}
			return false
		}
	}
	none := func(string) string { return "" }
	k8s := func(k string) string {
		if k == "KUBERNETES_SERVICE_HOST" {
			return "10.0.0.1"
		}
		return ""
	}
	for _, c := range []struct {
		name   string
		env    func(string) string
		exists func(string) bool
		want   string
	}{
		{"none", none, has(), ""},
		{"docker", none, has("/.dockerenv"), "docker"},
		{"podman", none, has("/run/.containerenv"), "podman"},
		{"kubernetes wins", k8s, has("/.dockerenv"), "kubernetes"},
	} {
		if got := Detect(c.env, c.exists); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
