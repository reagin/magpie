package codex

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/provider"
)

// codexTurnStateFor is how long a turn's state is kept after its last
// use: a turn's tool calls come seconds or minutes apart.
const codexTurnStateFor = 2 * time.Hour

var TurnStates = struct {
	sync.Mutex
	ByTurn  map[string]TurnState // account + thread + turn → state
	ByState map[string]TurnState // state → account
}{ByTurn: map[string]TurnState{}, ByState: map[string]TurnState{}}

type TurnState struct {
	acct, state string
	at          time.Time
}

// TurnAccount is who a Codex account's request is signed as: the
// account (agent and user) and the workspace it signs into, two seats of
// one email being two accounts.
func TurnAccount(p provider.Provider, signed http.Header) string {
	if p.Account == nil || p.Account.Agent != "codex" {
		return ""
	}
	return p.Account.UsageAgent() + "\x00" + strings.ToLower(p.Account.User) + "\x00" + signed.Get("chatgpt-account-id")
}

// HeardCodexTurnState records the turn state acct's reply says for turn.
func HeardCodexTurnState(acct, turn string, res *http.Response) {
	if acct == "" || res == nil {
		return
	}
	v := res.Header.Get("X-Codex-Turn-State")
	if v == "" {
		return
	}
	now := time.Now()
	TurnStates.Lock()
	defer TurnStates.Unlock()
	if len(TurnStates.ByState) > 4096 {
		for k, o := range TurnStates.ByState {
			if now.Sub(o.at) > codexTurnStateFor {
				delete(TurnStates.ByState, k)
			}
		}
		for k, o := range TurnStates.ByTurn {
			if now.Sub(o.at) > codexTurnStateFor {
				delete(TurnStates.ByTurn, k)
			}
		}
	}
	st := TurnState{acct: acct, state: v, at: now}
	TurnStates.ByState[v] = st
	if turn != "" {
		TurnStates.ByTurn[acct+"\x00"+turn] = st
	}
}

// TurnStateOf is the turn state a request of turn goes to acct with:
// the one the agent sent (in, its headers) when acct's reply said it, else
// the one acct's reply said for the turn, else "".
func TurnStateOf(in http.Header, acct, turn string) string {
	if acct == "" {
		return ""
	}
	now := time.Now()
	TurnStates.Lock()
	defer TurnStates.Unlock()
	if v := in.Get("X-Codex-Turn-State"); v != "" {
		if o, ok := TurnStates.ByState[v]; ok && o.acct == acct && now.Sub(o.at) <= codexTurnStateFor {
			o.at = now
			TurnStates.ByState[v] = o
			return v
		}
	}
	if turn == "" {
		return ""
	}
	k := acct + "\x00" + turn
	o, ok := TurnStates.ByTurn[k]
	if !ok || now.Sub(o.at) > codexTurnStateFor {
		return ""
	}
	o.at = now
	TurnStates.ByTurn[k] = o
	return o.state
}
