package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/mcp/coderun"
)

// The router's code mode: one tool, run_code, runs a script that calls the
// router's tools and gives back only what the script returns and logs. A
// model that needs several calls, or one call whose answer it reads only
// part of, makes one call in place of many, and the answers it doesn't
// need never reach its context. The script runs in moejs, a JavaScript
// interpreter with nothing of the computer's: no files, network,
// processes, require or import, in a process of its own (coderun: a
// builtin that misses the interrupt could take magpie's memory or a core
// with it), HubCodeRunning of them at once. What it can reach is the
// tools the agent's router gives it, each run as call_tool runs one
// (hubCall: the key's limit, the servers the caller is given, the
// Library's off tools, a row of the request log each). settings'
// RouterNoCode turns it off.

// hubCodeTurns are the scripts running now (HubCodeRunning).
var hubCodeTurns = struct {
	sync.Mutex
	n int
	c *sync.Cond
}{}

// hubCodeTurn waits for a script's turn, HubCodeQueue at most and while
// ctx lasts: free gives it back.
func hubCodeTurn(ctx context.Context) (free func(), ok bool) {
	ctx, cancel := context.WithTimeout(ctx, mcpserver.HubCodeQueue)
	defer cancel()
	hubCodeTurns.Lock()
	defer hubCodeTurns.Unlock()
	if hubCodeTurns.c == nil {
		hubCodeTurns.c = sync.NewCond(&hubCodeTurns.Mutex)
	}
	stop := context.AfterFunc(ctx, func() {
		hubCodeTurns.Lock()
		hubCodeTurns.c.Broadcast()
		hubCodeTurns.Unlock()
	})
	defer stop()
	for hubCodeTurns.n >= mcpserver.HubCodeRunning {
		if ctx.Err() != nil {
			return nil, false
		}
		hubCodeTurns.c.Wait()
	}
	hubCodeTurns.n++
	return sync.OnceFunc(func() {
		hubCodeTurns.Lock()
		hubCodeTurns.n--
		hubCodeTurns.c.Broadcast()
		hubCodeTurns.Unlock()
	}), true
}

// hubCodeRun answers run_code: the script in args run against ts, the
// agent's tools.
func (s *Server) hubCodeRun(r *http.Request, agent string, ts []mcpserver.NamedTool, args json.RawMessage) any {
	var p struct {
		Code string          `json:"code"`
		Args json.RawMessage `json:"args"`
	}
	if err := json.Unmarshal(args, &p); err != nil {
		return mcpserver.Reject(mcpserver.HubCodeTool + " takes {\"code\": \"<JavaScript>\"}: " + err.Error())
	}
	if strings.TrimSpace(p.Code) == "" {
		return mcpserver.Reject(mcpserver.HubCodeTool + " needs code: the body of an async function that calls tools[\"<server>__<tool>\"](args) and returns what you need.")
	}
	// a key over its limit starts no process: its calls would be refused
	// one by one. Not held for the script, whose own calls each are.
	release, err := reserveFor(access.Caller(r.Context()), int64(len(args)), "", limitClock())
	if err != nil {
		return mcpserver.ErrorResult(err)
	}
	release()
	free, ok := hubCodeTurn(r.Context())
	if !ok {
		return mcpserver.ToolResult(fmt.Sprintf("Code mode is busy: %d scripts are running. Try again shortly, or call the tools directly.", mcpserver.HubCodeRunning), true)
	}
	defer free()
	call := func(ctx context.Context, name string, inner json.RawMessage) (any, error) {
		t, ok := hubCallNamed(ctx, ts, agent, name)
		if !ok {
			why := "no tool is called " + name
			if ms := mcpserver.HubNear(ts, name); len(ms) > 0 {
				near := make([]string, 0, mcpserver.HubFindFull)
				for _, m := range ms[:min(len(ms), mcpserver.HubFindFull)] {
					near = append(near, m.Name)
				}
				why += "; close to it: " + strings.Join(near, ", ")
			}
			return nil, errors.New(why)
		}
		// each call is a row of its own, as call_tool's is; the script's
		// own row stays run_code's
		use := &mcpserver.Use{}
		start := time.Now()
		cr := r.WithContext(context.WithValue(ctx, mcpserver.UseKey{}, use))
		res := s.hubCall(cr, agent, t, inner)
		ua, server, prov, model := use.Get()
		failure, rejected := mcpserver.Failure(res, nil)
		logMCPCall(r, ua, server, r.URL.Path, t.Name, prov, model, start, time.Since(start), failure, rejected)
		return res, nil
	}
	mcpserver.UseOf(r.Context()).As(mcpserver.HubAgentOf(agent))
	exe := mcpserver.HubCodeHelper
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return mcpserver.ToolResult("code mode couldn't start: "+err.Error(), true)
		}
	}
	names := make([]string, len(ts))
	for i, t := range ts {
		names[i] = t.Name
	}
	return coderun.Run(r.Context(), exe, coderun.Script{Code: p.Code, Args: p.Args, Tools: names}, coderun.Limits{
		Calls: mcpserver.HubCodeCalls, AtOnce: mcpserver.HubCodeAtOnce, Max: mcpserver.HubCodeMax, Heap: mcpserver.HubCodeHeap, Wait: mcpserver.HubCodeBudget(ts),
	}, call)
}
