package upgrade

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// assetsFile reads scripts/assets.txt, the one written copy of the release layout.
func assetsFile(t *testing.T) (map[string]string, string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "scripts", "assets.txt"))
	if err != nil {
		t.Fatal(err)
	}
	kv := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(string(raw)))
	for sc.Scan() {
		line := sc.Text()
		if k, v, ok := strings.Cut(line, "="); ok && !strings.HasPrefix(line, "#") {
			kv[k] = v
		}
	}
	return kv, string(raw)
}

// The file is sourced as shell by build.sh, formula.sh, deb.sh and the release workflow, so
// every line is a comment or a plain NAME=value with no quoting, spaces or substitutions.
func TestAssetsFileIsPlainShellAssignments(t *testing.T) {
	_, raw := assetsFile(t)
	ok := regexp.MustCompile(`^[a-z_]+=[A-Za-z0-9._/-]+$`)
	for _, l := range strings.Split(raw, "\n") {
		if l != "" && !strings.HasPrefix(l, "#") && !ok.MatchString(l) {
			t.Errorf("scripts/assets.txt line %q is not NAME=value of plain characters", l)
		}
	}
}

// Asset, Entry and the unpack rule are the layout scripts/assets.txt names; build.sh sources
// that file and get.sh carries a copy of its lines, which must stay equal.
func TestAssetLayoutMatchesAssetsFile(t *testing.T) {
	kv, raw := assetsFile(t)
	for _, c := range [][2]string{{"linux", "amd64"}, {"linux", "arm64"}, {"darwin", "amd64"}, {"darwin", "arm64"}} {
		name := kv["asset_prefix"] + "-" + c[0] + "-" + c[1]
		if got, want := Asset(c[0], c[1]), name+kv["archive_ext"]; got != want {
			t.Errorf("Asset(%s, %s) = %q, assets.txt says %q", c[0], c[1], got, want)
		}
		if got, want := Entry(Asset(c[0], c[1])), name+"/"+kv["archive_entry"]; got != want {
			t.Errorf("Entry = %q, assets.txt says %q", got, want)
		}
	}
	// Windows: a .zip holding ahto.exe, named in assets.txt too.
	wname := kv["asset_prefix"] + "-windows-amd64"
	if got, want := Asset("windows", "amd64"), wname+kv["windows_archive_ext"]; got != want {
		t.Errorf("Asset(windows, amd64) = %q, assets.txt says %q", got, want)
	}
	if got, want := Entry(Asset("windows", "amd64")), wname+"/"+kv["windows_archive_entry"]; got != want {
		t.Errorf("Entry(windows) = %q, assets.txt says %q", got, want)
	}
	if WindowsArchiveExt != kv["windows_archive_ext"] || WindowsArchiveEntry != kv["windows_archive_entry"] {
		t.Errorf("windows constants differ from assets.txt: %v", kv)
	}
	if ps, err := os.ReadFile(filepath.Join("..", "..", "scripts", "get.ps1")); err != nil {
		t.Fatal(err)
	} else if !strings.Contains(string(ps), "'"+wname+kv["windows_archive_ext"]+"'") || !strings.Contains(string(ps), wname+`\`+kv["windows_archive_entry"]) {
		t.Errorf("scripts/get.ps1 does not name the Windows asset layout of assets.txt")
	}
	// The light archives and the two sums files: the light prefix is the full one plus -light,
	// and every name build.sh, verify-release.sh and release-sums.sh use comes from these lines (#883).
	if kv["light_prefix"] != kv["asset_prefix"]+"-light" {
		t.Errorf("light_prefix = %q, want %q", kv["light_prefix"], kv["asset_prefix"]+"-light")
	}
	if kv["sums_name"] == "" || kv["light_sums_name"] == "" || kv["sums_name"] == kv["light_sums_name"] {
		t.Errorf("sums_name and light_sums_name must be set and differ: %v", kv)
	}
	if ArchiveExt != kv["archive_ext"] || ArchiveEntry != kv["archive_entry"] || assetPrefix != kv["asset_prefix"] {
		t.Errorf("constants differ from assets.txt: %v", kv)
	}

	sh, err := os.ReadFile(filepath.Join("..", "..", "scripts", "get.sh"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?s)# --- assets\.txt:[^\n]*\n(.*?)# --- end of assets\.txt ---`).FindSubmatch(sh)
	if m == nil {
		t.Fatal("scripts/get.sh has no assets.txt block")
	}
	var want []string
	for _, l := range strings.Split(raw, "\n") {
		if l != "" && !strings.HasPrefix(l, "#") {
			want = append(want, l)
		}
	}
	if got := strings.Fields(string(m[1])); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("get.sh's copy of assets.txt differs:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	build, err := os.ReadFile(filepath.Join("..", "..", "scripts", "build.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(build), ". scripts/assets.txt") {
		t.Error("scripts/build.sh does not source scripts/assets.txt")
	}
}
