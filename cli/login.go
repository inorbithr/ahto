package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/git"
)

// loginRow is one line of `ahto login`: a login source and what it gave. It never
// holds the password or token.
type loginRow struct {
	Source string `json:"source"`
	Found  bool   `json:"found"`
	User   string `json:"user,omitempty"`
	Note   string `json:"note,omitempty"`
}

// LoginCommand returns the "login" command: it shows which login ahto would use for an
// https remote and, given a repository, checks the remote takes it. With --with-token
// it keeps a token from stdin in the user's git credential helper.
func LoginCommand() *ucli.Command {
	return &ucli.Command{
		Name:      "login",
		Usage:     "show, check or keep the login for an https remote",
		Category:  "Look after the lake",
		ArgsUsage: "<host or repository URL>",
		Description: "ahto looks for a login only when a remote asks for one, in this order: the URL, " +
			"lake.git.credentials, the GH_TOKEN, GITHUB_TOKEN, GH_ENTERPRISE_TOKEN, GITLAB_TOKEN and " +
			"CI_JOB_TOKEN variables, your git credential helpers, then gh and glab. " +
			"`ahto login github.com` lists what each source holds; `ahto login https://host/org/repo` " +
			"also checks the remote takes it; `ahto login --with-token host < token.txt` keeps a token in " +
			"your git credential helper. No token is ever printed.",
		Flags: []ucli.Flag{
			outputFlag(),
			&ucli.BoolFlag{Name: "with-token", Usage: "read a token from stdin and keep it in your git credential helper"},
			&ucli.StringFlag{Name: "username", Usage: "the user name sent with the token (default " + git.DefaultUsername + "; Bitbucket wants your account name or x-token-auth)"},
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			if cmd.Args().Len() != 1 {
				return errors.New("login: give one host or repository URL")
			}
			cfg, _ := config.FromContext[Settings](ctx)
			s := cfg.Lake.Git
			t, repo, err := loginTarget(cmd.Args().First())
			if err != nil {
				return err
			}
			if cmd.Bool("with-token") {
				return storeToken(ctx, cmd, s, t)
			}
			return showLogins(ctx, cmd, s, t, repo)
		},
	}
}

// loginTarget reads a host (github.com, git.example.com:8443) or a repository URL.
// repo is the fetch URL when a repository was given.
func loginTarget(arg string) (git.Target, string, error) {
	raw := arg
	if !strings.Contains(arg, "/") && !strings.Contains(arg, "@") {
		raw = "https://" + arg // a bare host goes through the same checks as a URL
	}
	n, err := git.NormalizeURL(raw)
	if err != nil {
		return git.Target{}, "", fmt.Errorf("login: %w", err)
	}
	if n.Scheme != "https" && n.Scheme != "http" {
		return git.Target{}, "", fmt.Errorf("login: %s is a %s remote; ahto logs in to https remotes only, an ssh remote uses your ssh keys and agent", git.Redact(arg), n.Scheme)
	}
	t := git.Target{Scheme: n.Scheme, Host: n.Host, Path: n.Path, User: n.User}
	if strings.Trim(n.Path, "/") == "" {
		return t, "", nil
	}
	return t, n.FetchURL, nil
}

func showLogins(ctx context.Context, cmd *ucli.Command, s git.Settings, t git.Target, repo string) error {
	var rows []loginRow
	tbl := table{Header: []string{"SOURCE", "RESULT"}}
	for f := range s.Logins(ctx, t) {
		r := loginRow{Source: f.Source, Note: f.Note}
		res := f.Note
		if f.Login != nil {
			r.Found, r.User = true, f.Login.Username
			res = "a login for user " + f.Login.Username
		}
		rows = append(rows, r)
		tbl.Rows = append(tbl.Rows, []string{f.Source, res})
	}
	if err := printRecords(cmd, rows, nil, tbl); err != nil {
		return err
	}
	if repo == "" {
		return nil
	}
	runner, err := git.NewRunner(s, t)
	if err != nil {
		return err
	}
	if _, err := runner.LsRemote(ctx, repo, []string{"HEAD"}); err != nil {
		return err
	}
	w := cmd.Root().ErrWriter
	if src := runner.LoginSource(); src != "" {
		_, _ = fmt.Fprintf(w, "%s%s takes the login from %s\n", t.Host, t.Path, src)
	} else {
		_, _ = fmt.Fprintf(w, "%s%s needs no login\n", t.Host, t.Path)
	}
	return nil
}

// storeToken keeps a token from stdin in the user's git credential helper.
func storeToken(ctx context.Context, cmd *ucli.Command, s git.Settings, t git.Target) error {
	in := cmd.Root().Reader
	b, err := io.ReadAll(io.LimitReader(in, 64<<10))
	if err != nil {
		return fmt.Errorf("login: reading the token from stdin: %w", err)
	}
	tok := strings.TrimSpace(string(b))
	if tok == "" {
		return errors.New("login: no token on stdin; pipe one in: ahto login --with-token " + t.Host + " < token.txt")
	}
	if err := git.StoreLogin(ctx, s, t, git.Login{Username: cmd.String("username"), Password: tok}); err != nil {
		return fmt.Errorf("login: %w", err)
	}
	_, _ = fmt.Fprintf(cmd.Root().ErrWriter, "kept the token for %s in your git credential helper\n", t.Host+t.Path)
	return nil
}
