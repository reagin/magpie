package sessions

import (
	"bytes"
	"encoding/json"
	"math"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/pi"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// Pi's and omp's calls (#1951, Elenoxe: Pi in WSL on its own provider
// never reached Usage). Read from the session files Sessions reads
// (pi.go, omp.go), as Pi 1.1.0 and omp 18.9.1 wrote them in a sandbox
// against a relay of their own: each model response is an assistant
// message, written as it ended, naming the provider and model that
// answered and its usage (input without the cache, output with the
// reasoning); Pi adds durationMs, omp duration and ttft:
//
//	{"type":"message","id":"36b3bbef","parentId":"807675bc",
//	 "timestamp":"2026-10-13T07:47:34.522Z","message":{"role":"assistant",
//	 "content":[…],"api":"openai-completions","provider":"relay",
//	 "model":"deepseek-v4","usage":{"input":201,"output":30,"cacheRead":1000,
//	 "cacheWrite":0,"reasoning":0,"totalTokens":1231,…},"stopReason":"stop",
//	 "timestamp":1791877653894,"responseId":"chatcmpl-fake1","durationMs":628}}
//
// The calls outside the conversation are counted too, as Sessions counts
// them: "usage" and omp's "model_usage" entries, each naming its provider
// and model, and a compaction's, a branch summary's or a tool's result's
// usage, on the model and provider in use. A call that failed is written
// with no usage, and is none.
//
// A call made through magpie's own entry (provider "magpie", which
// internal/agent's pi.go and omp.go write, "dial" before the rename) is the
// gateway's to count: it logged the call itself, with the provider and
// account that answered. Cindy's Pi names it otherwise: Cindy gives a
// custom provider it imports the link's id and eight hex digits of a new
// UUID (its import parser: `${id.slice(0,24)}-${randomUUID().slice(0,8)}`),
// so magpie's link, id "magpie" (internal/agent's cindy.go), is
// "magpie-beedee1a" there, and a call through it was counted twice: by the
// gateway, and again here as Cindy's own (jealousy03888 on Discord, ZCode's
// GLM-5.3 in Cindy listed once as a gateway request and once as a local
// session).
//
// A provider the user added to Pi's models.json by hand, pointed at this
// magpie's gateway, has a name of the user's own, and a model of another
// provider can be given the gateway's base URL of its own. Their calls are
// the gateway's too, by the address (piGatewayCall, #7193). Raft's agents
// on Pi read the user's Pi folder, and Step Code's models.json is in Pi's
// form. Like zcodeGateway this reads the configuration as it is when the
// session is read.
//
// A fork (pi --fork, /fork) starts with a copy of its parent's entries, ids
// and times kept: they are the parent's calls, left out of the fork as
// Sessions leaves them (written before its header), and a call is keyed by
// its entry's id and time, so Calls counts one twice in no case.

// piCallFiles are Pi's and omp's session files, here and in WSL.
func piCallFiles() []store.File {
	out := append(piFiles(), raftFiles()...)
	out = append(out, cindyFiles()...)
	out = append(out, stepcodeFiles()...)
	out = append(out, ompFiles()...)
	return append(out, wslFiles("pi", "raft", "omp", "stepcode")...)
}

// piGatewayCall is pi.Gateway for a call of the read st is in, and also
// whether its provider, or its model with a base URL of its own, is at
// the gateway's address in the agent's models.json. That file is read
// once a read (pi.PiCarry.gateway).
func piGatewayCall(st *store.CallFile, agent, provider, model string) bool {
	if pi.Gateway(agent, provider) {
		return true
	}
	p := st.Pi
	if p == nil {
		return false
	}
	if p.Gateway == nil {
		p.Gateway = pi.ModelsGateway(piModelsDir(st))
	}
	if at, ok := p.Gateway.Models[provider+"\x00"+model]; ok {
		return at
	}
	return p.Gateway.Providers[provider]
}

// piModelsDir is the folder of the models.json st's agent reads: Pi's for
// Pi and for Raft's agents on Pi (.pi-sessions), Step Code's for Step
// Code, "" for any other (Raft's built-in runtime has an agent folder of
// its own) and for a file in WSL, whose agent reads one in its distro.
func piModelsDir(st *store.CallFile) string {
	if inWSL(st.Path) {
		return ""
	}
	switch st.Agent {
	case "pi":
		return pi.Dir()
	case "raft":
		if filepath.Base(filepath.Dir(st.Path)) == ".pi-sessions" {
			return pi.Dir()
		}
	case "stepcode":
		return StepCodeDir()
	}
	return ""
}

// piCallsBegin starts a session file read from its start.
func piCallsBegin(st *store.CallFile, f store.File) {
	st.Session = strings.TrimPrefix(f.Key, f.Agent+":")
	st.Pi = &store.PiCarry{StepTimes: f.Agent == "stepcode"}
}

// piCallsKept is whether st holds what reading on needs: a disk shard
// written before the carry was kept there does not, and its file is read
// whole again once it changes.
func piCallsKept(st *store.CallFile) bool { return st.Pi != nil }

// readPiCallLine reads one line of a Pi or omp session file.
func readPiCallLine(st *store.CallFile, b []byte) {
	if st.Agent == "stepcode" && len(b) <= store.MaxLine && bytes.Contains(b, stepProvenance) {
		stepcodeTimed(st, b)
		return
	}
	if len(b) == 0 || len(b) > store.MaxLine || !(bytes.Contains(b, pi.Used) || bytes.Contains(b, pi.Header) || bytes.Contains(b, pi.Model)) {
		return
	}
	var l pi.CallLine
	if json.Unmarshal(b, &l) != nil {
		return
	}
	p := st.Pi
	switch l.Type {
	case "session":
		if !p.Header {
			p.Header, p.Cwd = true, l.Cwd
			if l.Parent != "" {
				p.Since, _ = time.Parse(time.RFC3339Nano, l.Timestamp)
			}
		}
	case "model_change":
		prov, id := l.Provider, l.ModelID
		if id == "" {
			prov, id, _ = strings.Cut(l.Model, "/")
		}
		if id != "" {
			p.Provider, p.Model = prov, id
		}
	case "message":
		if m := l.Message; m != nil && m.Role == "assistant" && m.Model != "" {
			p.Provider, p.Model = m.Provider, m.Model
		}
	}
	if c, ok := piCall(st, st.Agent, l, p.Provider, p.Model); ok && !c.Time.Before(p.Since) {
		c.Cwd = st.Str(p.Cwd)
		st.Calls = append(st.Calls, c)
	}
}

// piCall is an entry as a call, on the provider and model in use for the
// usage that names none.
func piCall(st *store.CallFile, agent string, l pi.CallLine, provider, model string) (store.Call, bool) {
	var u *pi.Usage
	var millis, ttft int64
	switch l.Type {
	case "message":
		m := l.Message
		if m == nil {
			return store.Call{}, false
		}
		u = m.Usage
		// a pi-subagents result's: its subagents' own files hold the calls
		if m.Role != "assistant" && pi.SubagentsRead(agent, st.Session, m.Details) {
			return store.Call{}, false
		}
		if m.Role == "assistant" {
			provider, model = m.Provider, m.Model
			millis = int64(math.Round(max(m.DurationMs, m.Duration)))
			ttft = int64(math.Round(m.TTFT))
		}
	case "usage", "model_usage":
		u, provider, model = l.Usage, l.Provider, l.Model
	case "compaction", "branch_summary":
		u = l.Usage
	default:
		return store.Call{}, false
	}
	if u == nil || model == "" || piGatewayCall(st, agent, provider, model) {
		return store.Call{}, false
	}
	if u.Input < 0 || u.Output < 0 || u.CacheRead < 0 || u.CacheWrite < 0 {
		return store.Call{}, false
	}
	// the entry's time: when the call ended, as a call's Time is
	at, _ := time.Parse(time.RFC3339Nano, l.Timestamp)
	if at.IsZero() {
		return store.Call{}, false
	}
	c := store.Call{
		Agent:    agent,
		Time:     at,
		Session:  st.Session,
		Model:    st.Str(model),
		Upstream: st.Str(provider),
		Tokens:   u.Tokens(),
		Millis:   max(millis, 0),
		TTFT:     max(ttft, 0),
	}
	if c.Tokens.Zero() {
		return store.Call{}, false
	}
	if l.ID != "" {
		c.Msg = st.Str(agent + ":" + l.ID + ":" + l.Timestamp)
	}
	return c, true
}
