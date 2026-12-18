package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/p2p"
)

// AskCommand returns the "ask" command: check what the owner answered to an ask.
func AskCommand() *ucli.Command {
	return &ucli.Command{
		Name:     "ask",
		Usage:    "check a kept answer of the owner to an ask",
		Category: "Agents and peers",
		Commands: []*ucli.Command{{
			Name:  "verify",
			Usage: "exit 0 only if a kept answer is the owner's device-signed go to merge one head",
			Description: "The record is the JSON the owner's device kept (signed, signature, key_id). " +
				"The keys file lists the paired device keys, one base64url key per line, # for notes; a link, a file that is not yours or one others can write is refused. " +
				"On a refusal it prints one plain reason and exits 1.",
			Flags: []ucli.Flag{
				&ucli.StringFlag{Name: "record", Usage: "the kept answer file", Required: true},
				&ucli.StringFlag{Name: "pr", Usage: "the pull request, owner/repo#number", Required: true},
				&ucli.StringFlag{Name: "head", Usage: "the full head commit id the go must name", Required: true},
				&ucli.StringFlag{Name: "keys", Usage: "the paired device keys file", Required: true},
			},
			Action: askVerify,
		}},
	}
}

func askVerify(_ context.Context, cmd *ucli.Command) error {
	repo, n, ok := strings.Cut(cmd.String("pr"), "#")
	pr, err := strconv.ParseInt(n, 10, 64)
	if !ok || repo == "" || err != nil || pr <= 0 {
		return errors.New("--pr is owner/repo#number")
	}
	rec, err := os.ReadFile(cmd.String("record"))
	if err != nil {
		return err
	}
	keys, err := readDeviceKeys(cmd.String("keys"))
	if err != nil {
		return err
	}
	a, err := p2p.VerifyAskRecord(rec, keys, p2p.AskWant{Repo: repo, PR: pr, Head: cmd.String("head")}, time.Now())
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(cmd.Root().Writer, "ok: %s answered %q for %s#%d\n", a.Ask, a.Option, a.Repo, a.PR)
	return err
}

// readDeviceKeys reads one base64url device key per line; a blank line and a # line are skipped.
func readDeviceKeys(path string) ([][]byte, error) {
	if err := identity.CheckTrustFile(path); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var keys [][]byte
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' {
			continue
		}
		k, err := base64.RawURLEncoding.DecodeString(line)
		if err != nil {
			return nil, fmt.Errorf("%s: a key line is not base64url", path)
		}
		keys = append(keys, k)
	}
	return keys, sc.Err()
}
