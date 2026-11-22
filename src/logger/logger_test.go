package logger

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

func TestNew(t *testing.T) {
	var buf bytes.Buffer
	l, err := New(Options{Level: "warn", Output: &buf})
	if err != nil {
		t.Fatal(err)
	}
	l.Info().Msg("dropped")
	l.Warn().Str("k", "v").Msg("kept")
	var line map[string]any
	if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
		t.Fatalf("not one JSON line: %q: %v", buf.String(), err)
	}
	if line["message"] != "kept" || line["level"] != "warn" || line["k"] != "v" || line["time"] == nil {
		t.Errorf("line = %v", line)
	}

	buf.Reset()
	l, err = New(Options{Format: FormatConsole, Output: &buf})
	if err != nil {
		t.Fatal(err)
	}
	l.Info().Msg("hello")
	if got := buf.String(); !strings.Contains(got, "INF hello") || strings.Contains(got, "\x1b[") {
		t.Errorf("console line = %q", got)
	}

	for _, o := range []Options{{Level: "loud"}, {Format: "xml"}} {
		if _, err := New(o); err == nil {
			t.Errorf("New(%+v) accepted", o)
		}
	}
}

func TestSetup(t *testing.T) {
	oldLog, oldCtx := log.Logger, zerolog.DefaultContextLogger
	t.Cleanup(func() { log.Logger, zerolog.DefaultContextLogger = oldLog, oldCtx })

	var buf bytes.Buffer
	if err := Setup(Options{Level: "debug", Output: &buf}); err != nil {
		t.Fatal(err)
	}
	log.Debug().Msg("global")
	zerolog.Ctx(t.Context()).Debug().Msg("from context")
	if got := buf.String(); !strings.Contains(got, `"global"`) || !strings.Contains(got, `"from context"`) {
		t.Errorf("output = %q", got)
	}
	if err := Setup(Options{Level: "loud"}); err == nil {
		t.Error("bad level accepted")
	}
}
