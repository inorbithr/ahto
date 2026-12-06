package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/query"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"
)

// numberWords are the counts docs/gateway.md spells out.
var numberWords = []string{"zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten", "eleven", "twelve", "thirteen", "fourteen", "fifteen"}

// ordinalWords are the places docs/gateway.md spells out, from first.
var ordinalWords = []string{"zeroth", "first", "second", "third", "fourth", "fifth", "sixth", "seventh", "eighth", "ninth", "tenth", "eleventh", "twelfth", "thirteenth", "fourteenth", "fifteenth"}

// The gateway page says how many backends and rpcs a gateway with no configuration has
// and which backend sign-in adds. Count them on a gateway built as `ahto serve` builds it
// and fail when the page says something else, so the page cannot go stale.
func TestGatewayDocCounts(t *testing.T) {
	t.Setenv(EnvPrefix+"SETTINGS_FILE", filepath.Join(t.TempDir(), "settings.yaml"))
	t.Setenv(EnvPrefix+"ENV", "development")
	t.Setenv(EnvPrefix+"PUBLIC", "")
	t.Setenv(EnvPrefix+"LOG_LEVEL", "")
	defer func(l zerolog.Logger) { log.Logger = l }(log.Logger)

	var backends, rpcs int
	o := Options{EnvPrefix: EnvPrefix}
	cmd := &ucli.Command{
		Name: "ahto", Flags: append(Flags(o), &ucli.StringFlag{Name: "listen"}), Before: Before[Settings](o),
		Writer: &bytes.Buffer{}, ErrWriter: &bytes.Buffer{},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			g, _, closeAll, err := gateway(ctx, cmd, nil, nil)
			if err != nil {
				return err
			}
			defer closeAll()
			backends, rpcs = len(g.Backends()), len(g.Rpcs())
			return nil
		},
	}
	if err := cmd.Run(t.Context(), []string{"ahto", "--lake", t.TempDir(), "--listen", "127.0.0.1:0"}); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(filepath.Join("..", "docs", "gateway.md"))
	if err != nil {
		t.Fatal(err)
	}
	page := strings.Join(strings.Fields(string(raw)), " ")
	m := regexp.MustCompile(`there are (\w+) backends, all inside the process, and (\d+) rpcs`).FindStringSubmatch(page)
	if m == nil {
		t.Fatal("docs/gateway.md no longer says \"there are N backends, all inside the process, and N rpcs\"; update this test with it")
	}
	if got := strconv.Itoa(rpcs); m[2] != got {
		t.Errorf("docs/gateway.md says %s rpcs, the default gateway has %s", m[2], got)
	}
	if backends >= len(numberWords) || m[1] != numberWords[backends] {
		t.Errorf("docs/gateway.md says %s backends, the default gateway has %d", m[1], backends)
	}
	// Sign-in adds one more backend, and the page names its place.
	if want := "adds a " + ordinalWords[min(backends+1, len(ordinalWords)-1)] + " backend"; backends+1 >= len(ordinalWords) || !strings.Contains(page, want) {
		t.Errorf("docs/gateway.md does not say %q", want)
	}
}

// The GetActivity row of the gateway page lists every bucket the code accepts.
func TestGatewayDocBuckets(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "docs", "gateway.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "| `GetActivity` |") {
			continue
		}
		for _, b := range query.Buckets {
			if !strings.Contains(line, "`"+b+"`") {
				t.Errorf("the GetActivity row of docs/gateway.md does not list the bucket %q: %s", b, line)
			}
		}
		return
	}
	t.Error("docs/gateway.md has no GetActivity row")
}
