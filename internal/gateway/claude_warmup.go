package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"

	"github.com/yetone/magpie/internal/bridge/claudetui"
	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/platform/proc"
	"github.com/yetone/magpie/internal/provider"
	providerclaude "github.com/yetone/magpie/internal/provider/claude"
)

// warmClaude sends a Claude account one "hi" through Claude Code, as the
// bridge runs it (claude.CLIArgs): none of its tools, settings or MCP
// servers, nothing kept on disk, at Haiku, the least an account's window
// is started by. configDir is a saved account's config directory, "" for
// the one Claude Code is signed in to.
func warmClaude(ctx context.Context, configDir string) error {
	return askClaude(ctx, configDir, "haiku")
}

// askClaude has Claude Code answer one "hi" at model, as warmClaude does;
// it is how a Claude account's model test runs (provider.ProbeClaudeVia),
// so the test asks Anthropic as Claude Code does, through Claude Code.
func askClaude(ctx context.Context, configDir, model string) error {
	binary, err := claude.Binary()
	if err != nil {
		return err
	}
	if claude.TUIOn() {
		return askClaudeTUI(ctx, binary, configDir, model)
	}
	tmp, err := os.MkdirTemp("", "magpie-claude-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	cmd := binary.Command(ctx, claude.WarmArgs(model)...)
	cmd.Dir = tmp
	cmd.Stdin = strings.NewReader("hi")
	env, err := binary.Proxied(ctx, claude.CleanClaudeEnv(os.Environ()))
	if err != nil {
		return err
	}
	cmd.Env = binary.Env(env, configDir)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	runErr := runClaudeTree(ctx, cmd, "a Claude Code test on "+model)
	if res, ok := claude.Result(out.Bytes()); ok && res.IsError {
		return errors.New("Claude Code: " + claude.Clip(res.Result))
	}
	if runErr != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(out.String())
		}
		if msg == "" {
			return runErr
		}
		return errors.New("Claude Code: " + claude.Clip(msg))
	}
	return nil
}

// askClaudeTUI is askClaude with the interactive mode on (claude.TUIOn),
// whose model requests are never -p: the "hi" is said in it,
// through its helper as the bridge runs it, and the run ends at its
// result.
func askClaudeTUI(ctx context.Context, binary claude.CLI, configDir, model string) error {
	if _, why := claude.MachineWhy(binary); why != "" {
		return claude.TUIErr(why)
	}
	work, done, err := claude.OneOffDir()
	if err != nil {
		return err
	}
	defer done()
	claude.TrustWork(binary, configDir, work)
	cmd, err := binary.TUICommand(ctx, claude.TUIWarmArgs(model)...)
	if err != nil {
		return err
	}
	cmd.Dir = work
	env, err := binary.Proxied(ctx, claude.CleanClaudeEnv(os.Environ()))
	if err != nil {
		return err
	}
	// the folder is magpie's own: asked whether to trust it, say yes
	env = append(env, claudetui.TrustEnv+"=1")
	env = append(env, claude.BypassEnv(true, configDir)...)
	env = append(env, claude.HelperDeadline(ctx)...)
	cmd.Env = binary.TUIEnv(binary.Env(binary.AsRoot(env), configDir), configDir)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	b, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": "hi"}}}})
	go func() { _, _ = stdin.Write(append(b, '\n')) }()
	// the run ends once it has its result, its input closed
	out := &claude.ResultLines{Done: func() { _ = stdin.Close() }}
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = out, &stderr
	runErr := runClaudeTree(ctx, cmd, "a Claude Code test on "+model)
	claude.DropOneOff(binary, configDir, work, out.Sid)
	if out.Res != nil {
		if out.Res.IsError {
			return errors.New("Claude Code: " + claude.Clip(out.Res.Result))
		}
		return nil
	}
	err = claude.OneOffErr(ctx, stderr.String(), runErr)
	claude.LogOneOff("a test on "+model, configDir, stderr.String(), err)
	return err
}

func init() {
	providerclaude.ProbeClaudeVia(askClaude)
	// Warm up now sends what the scheduled warm-up sends
	provider.WarmClaudeVia(warmClaude)
	providerclaude.UsageClaudeVia(claudeUsage)
}

// claudeUsage is what Claude Code's /usage prints for the account in
// configDir (empty for its own), run as askClaude runs it, with nothing of
// the user's settings and nothing kept. It always runs as -p, the
// interactive mode on or off (#5582): an interactive Claude Code (2.1.316)
// sends a model request as it starts, before anything is typed
// (probeQuotaStatus: haiku, max_tokens 1, "quota"), unless
// CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC is set, which also keeps
// /usage from loading. That request is counted, so on an account with no
// five-hour window open it started one: magpie's reads, at its start and
// as a window ended, opened the user's window with warm-up off. -p skips
// that request (it is sent only when interactive) and its /usage asks
// only the usage endpoint, and prints the plan's windows for a Claude
// subscription's sign-in (one with the user:profile scope; a setup-token
// account has none, and provider never reads one).
func claudeUsage(ctx context.Context, configDir string) (string, error) {
	binary, err := claude.Binary()
	if err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp("", "magpie-claude-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	cmd := binary.Command(ctx, claude.UsageArgs()...)
	cmd.Dir = tmp
	cmd.Stdin = strings.NewReader("")
	env, err := binary.Proxied(ctx, claude.UsageEnv())
	if err != nil {
		return "", err
	}
	cmd.Env = binary.Env(env, configDir)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	runErr := runClaudeTree(ctx, cmd, "a Claude Code /usage read")
	var full *claude.Full
	if errors.As(runErr, &full) {
		return "", runErr
	}
	if res, ok := claude.Result(out.Bytes()); ok {
		if res.IsError {
			return "", errors.New("Claude Code: " + claude.Clip(res.Result))
		}
		return res.Result + claude.ExtraUsage(out.Bytes(), res.Result), nil
	}
	msg := strings.TrimSpace(stderr.String())
	if msg == "" {
		msg = strings.TrimSpace(out.String())
	}
	if msg == "" && runErr != nil {
		return "", runErr
	}
	return "", errors.New("Claude Code: " + claude.Clip(msg))
}

// runClaudeTree runs a one-off Claude Code (a test, a /usage) and ends,
// with it, whatever it started: its context ending kills only the
// process magpie started, and on Windows that is cmd.exe running npm's
// claude.cmd, whose node went on running with nobody waiting for it
// (#1894). In a tree, a job on Windows and a session elsewhere, what is
// left once the head is gone is ended with it, and on Windows when magpie
// exits mid-run.
func runClaudeTree(ctx context.Context, cmd *exec.Cmd, what string) error {
	room, err := claudeRoom.take(ctx, what)
	if err != nil {
		return err
	}
	defer room(false)
	t, err := proc.StartTree(cmd)
	if err != nil {
		return err
	}
	return t.Wait()
}
