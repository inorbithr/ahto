package protocol

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The prompts the MCP server offers. A client shows each as a command the person picks
// (most show them as slash commands), so they start the common tasks the same way in
// every agent, with no file in the person's repository (RFC 0019).
const (
	PromptStart   = "ahto_start"
	PromptExplain = "ahto_explain"
	PromptReview  = "ahto_review"
)

// startText is the orientation every prompt begins with: the order of calls the
// instructions also give, as a message the agent reads.
const startText = `Use the ahto MCP tools to answer questions about git repositories.
1. Call source_list_repositories: every other tool takes the repository id it answers.
2. For a count, a ranking or anything across many commits or files, call source_get_schema once with table set to every table the query needs, comma separated, then source_run_query (DuckDB SQL, read only; it names a repository through the repositories table, no id needed).
3. For one symbol, call function_call with name explain_symbol and args {"name": "<symbol>"}; function_list names the other built-ins (impact, relevant_tests, explain_change, symbol_history, similar_code, hot_files, stale_files).
4. To read code, call source_find_files or source_search, then source_get_file with start_line and end_line.
5. For security, call security_get_posture, then security_list_findings.
An answer over max_bytes says _truncated: call again with skip set to its next_skip, or read on from next_start_line.`

type promptSpec struct {
	prompt *mcp.Prompt
	task   func(args map[string]string) string
}

func prompts() []promptSpec {
	repo := &mcp.PromptArgument{Name: "repo", Description: "The repository: its id, name or identity key. Empty: ask source_list_repositories."}
	return []promptSpec{
		{
			prompt: &mcp.Prompt{Name: PromptStart, Title: "ahto: start",
				Description: "How to answer questions about the repositories in ahto, and which tool to call when."},
			task: func(map[string]string) string {
				return "List the repositories in ahto and say in two lines what each is."
			},
		},
		{
			prompt: &mcp.Prompt{Name: PromptExplain, Title: "ahto: explain a symbol",
				Description: "Explain one symbol: its definition, callers, callees, tests, changes and owners.",
				Arguments: []*mcp.PromptArgument{
					{Name: "symbol", Description: "The symbol's name, for example Run or Service.Run.", Required: true}, repo,
				}},
			task: func(a map[string]string) string {
				return fmt.Sprintf("Explain the symbol %q%s. Call function_call with name explain_symbol first, "+
					"read its definition with source_get_file, and say who calls it, what it calls, which tests reach it "+
					"and what changed it last.", a["symbol"], inRepo(a))
			},
		},
		{
			prompt: &mcp.Prompt{Name: PromptReview, Title: "ahto: review a commit",
				Description: "Review one commit: what it changes, what that reaches, and the tests that cover it.",
				Arguments: []*mcp.PromptArgument{
					{Name: "commit", Description: "A commit id, branch or tag. Empty: the default branch head."}, repo,
				}},
			task: func(a map[string]string) string {
				c := a["commit"]
				if c == "" {
					c = "HEAD"
				}
				return fmt.Sprintf("Review commit %s%s. Call source_get_commit, then function_call with name impact "+
					"and the commit's paths, then source_get_review. Say what changed, what it reaches, which tests cover "+
					"it and what looks wrong.", c, inRepo(a))
			},
		},
	}
}

func inRepo(a map[string]string) string {
	if r := strings.TrimSpace(a["repo"]); r != "" {
		return " in repository " + r
	}
	return ""
}

// addPrompts adds the prompts to an MCP server. A prompt's answer is one user message:
// the orientation, then the task with its arguments.
func addPrompts(s *mcp.Server) {
	for _, p := range prompts() {
		task := p.task
		s.AddPrompt(p.prompt, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
			var args map[string]string
			if req.Params != nil {
				args = req.Params.Arguments
			}
			for _, a := range p.prompt.Arguments {
				if a.Required && strings.TrimSpace(args[a.Name]) == "" {
					return nil, fmt.Errorf("prompt %s needs the argument %s", p.prompt.Name, a.Name)
				}
			}
			return &mcp.GetPromptResult{
				Description: req.Params.Name,
				Messages: []*mcp.PromptMessage{{
					Role:    "user",
					Content: &mcp.TextContent{Text: startText + "\n\nTask: " + task(args)},
				}},
			}, nil
		})
	}
}
