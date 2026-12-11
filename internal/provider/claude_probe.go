package provider

// A Claude account is tested as it is used: by Claude Code itself, never
// by a request magpie makes to Anthropic's API with the account's sign-in.

import (
	"context"
	"net/http"
	"time"

	"github.com/yetone/magpie/internal/platform/probelog"
	"github.com/yetone/magpie/internal/provider/claude"
)

// testClaude is a Claude account's test of model, run by Claude Code.
func (p Provider) testClaude(ctx context.Context, model string) Result {
	r := Result{Protocol: Anthropic, Model: model, Account: p.Account.User}
	if model == "" {
		r.Error = "no model to try: expose one, or refresh the model list"
		return r
	}
	if claude.CLIProbe == nil {
		r.Error = "Claude Code isn't available to run the test"
		return r
	}
	ctx, cancel := context.WithTimeout(ctx, claude.Wait)
	defer cancel()
	dir, _, err := p.Account.Token(ctx)
	if err != nil {
		r.Error = err.Error()
		return r
	}
	start := time.Now()
	version := ClaudeLoginVersion(p.Account.User)
	err = claude.CLIProbe(probelog.Taken(ctx), dir, model)
	r.Millis = time.Since(start).Milliseconds()
	// Claude Code sent it, not a client of magpie's: written down from
	// what it came to
	status, msg := http.StatusOK, ""
	if err != nil {
		status, msg = 0, err.Error()
	}
	probelog.NoteResult(probelog.WithModel(ctx, model), "claude -p", start, status, msg)
	if err != nil {
		NoteClaudeSignInFailure(p.Account.User, version, err.Error())
		r.Error = err.Error()
		return r
	}
	r.OK = true
	return r
}

// isClaudeAccount is whether p is a Claude subscription account.
func (p Provider) isClaudeAccount() bool { return p.Account != nil && p.Account.Agent == "claude" }
