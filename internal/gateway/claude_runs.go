package gateway

// GET /v1/magpie/claude-runs: the Claude Code processes the Claude
// subscription's bridge has running, for `magpie claude-code runs`.
//
// Each conversation on a Claude account is answered by a real Claude Code
// (`claude -p`), with magpie's MCP helper (`magpie claude-mcp-helper`)
// beside it for the client's tools, and a run is kept for the
// conversation's next turn (claude.IdleMost, claude.IdleLongest) or while it waits on
// the client's tool results (parkLongest, its 30-minute timer). Claude
// Code's parallel subagents are conversations of their own, so a session
// that starts many has many pairs running. In Activity Monitor or Task
// Manager they show as Claude Code's version ("2.1.311": its binary is
// named so) and "magpie", with nothing to say they are magpie's or why
// they stay (@Candydidi3 on X: "magpie里拉起很多子进程"). This lists each
// with its pid, model, account, what it waits for and since when.
//
// With ?screen=1 each run of Claude Code's interactive mode (claudetui)
// has its screen as it stands too, masked as the logs are (claude.ScreenSafe),
// for `magpie claude-code screen` and the Claude editor's look at it: a
// run that seems stuck shows where (FremontDango on Discord, #8075). It
// is read from the helper, which only reads it: nothing is typed.

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/bridge/claudetui"
	"github.com/yetone/magpie/internal/gateway/backend"
	"github.com/yetone/magpie/internal/gateway/backend/claude"
)

// claudeRunList is the bridge's runs, oldest first, and claudeRoom's count;
// with screens, each one's screen as it stands (screen).
func (b *subscriptionBridge) claudeRunList(ctx context.Context, screens bool) claude.ClaudeRuns {
	type seen struct {
		run  *subscriptionRun
		idle time.Time
	}
	var all []seen
	b.mu.Lock()
	for _, r := range b.runs {
		s := seen{run: r}
		if r.idleKey != "" && b.idle[r.idleKey] == r {
			s.idle = r.idleAt
		}
		all = append(all, s)
	}
	b.mu.Unlock()
	out := claude.ClaudeRuns{Object: "claude-runs", Runs: []claude.ClaudeRun{}, IdleMost: claude.IdleMost, IdleFor: claude.IdleLongest}
	var listed []*subscriptionRun // out.Runs' runs, in their order
	for _, s := range all {
		r := s.run
		r.mu.Lock()
		closed, parked, tree, active, ends := r.closed, r.parkedAt, r.tree, r.active, r.ends
		r.mu.Unlock()
		if closed {
			continue
		}
		user, _ := claude.OwnerAccount(r.owned())
		c := claude.ClaudeRun{PID: r.pid(), Model: r.model, Account: user, Started: r.started, State: "answering", Since: active, Ends: ends}
		switch {
		case !s.idle.IsZero():
			c.State, c.Since = "idle", s.idle
		case !parked.IsZero():
			c.State, c.Since = "tools", parked
		}
		if c.Since.IsZero() {
			c.Since = r.started
		}
		if tree != nil {
			if rss, ok := claude.RunRSS(tree); ok {
				c.RSS = rss
			}
		}
		out.Runs = append(out.Runs, c)
		listed = append(listed, r)
	}
	if screens {
		// each asked at once: a helper that doesn't answer holds up
		// claude.ScreenWait, not the others' looks
		var looks sync.WaitGroup
		for i, r := range listed {
			looks.Go(func() {
				out.Runs[i].Screen, out.Runs[i].ScreenWhy = r.screen(ctx)
			})
		}
		looks.Wait()
	}
	slices.SortFunc(out.Runs, func(a, b claude.ClaudeRun) int { return a.Started.Compare(b.Started) })
	claudeRoom.mu.Lock()
	out.Live = claudeRoom.live
	claudeRoom.mu.Unlock()
	out.Most, out.MostWhy = claude.RunsMost()
	return out
}

// claudeRuns answers ClaudeRunsPath, to a program on this computer only:
// it names the accounts and models in use.
func (s *Server) claudeRuns(w http.ResponseWriter, r *http.Request) {
	if why := profileRefused(r, "list of Claude Code processes", "magpie claude-code runs"); why != "" {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": map[string]any{"message": why}})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, s.subscription.claudeRunList(r.Context(), r.URL.Query().Get("screen") == "1"))
}

// screen is the interactive Claude Code's screen as it stands, masked
// (claude.ScreenSafe), asked of its helper (claudetui.ScreenRequest); or why
// there is none.
func (r *subscriptionRun) screen(ctx context.Context) ([]string, string) {
	r.mu.Lock()
	tui, in := r.tui, r.stdin != nil
	r.mu.Unlock()
	if !tui || !in {
		return nil, "Claude Code runs as claude -p here, which draws no screen"
	}
	reply, err := r.control(ctx, claude.ScreenPrefix+backend.RandomToken(), map[string]any{"subtype": claudetui.ScreenRequest}, claude.ScreenWait)
	switch {
	case err != nil:
		return nil, "the screen couldn't be read: " + claude.LogSafe(err.Error())
	case reply.Subtype != "success":
		return nil, "the screen couldn't be read: " + claude.LogSafe(reply.Error)
	case len(reply.Response.Rows) == 0:
		return nil, "Claude Code hasn't drawn anything yet"
	}
	return claude.ScreenSafe(reply.Response.Rows), ""
}
