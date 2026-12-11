package codex

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/internal/provider/catalog"
)

// ClaudeThroughMagpie is set by the agent package: whether Claude Code's
// settings send its requests to magpie's gateway (ANTHROPIC_BASE_URL),
// whatever its model and however it signs in there. NextLogin then never
// moves its sign-in (claudeOnGateway). false until it is set, and in a
// process without the agent package.
var ClaudeThroughMagpie = func() bool { return false }

// LoginSwitchEvery is how often the account each agent is on is looked at.
const LoginSwitchEvery = 5 * time.Minute

// NearOutEvery is how often the account Codex is signed in to is read
// while it is near out (codexNearOut) or out: the Codex app greys its Send
// from its own reading, and magpie takes the turns over only once its
// reading says the account is out too, so five minutes apart left Send
// grey for up to five (Ethereal499 on X). Read again as soon after the
// reset, magpie gives the app its ChatGPT side back as soon.
const NearOutEvery = time.Minute

// NearShare is the share of a window past which the account counts
// near out.
const NearShare = 90

// IdleAfter is how long no Codex session file has been written for
// Codex to count idle, and IdleLookEvery how often the account Codex
// is signed in to is read then, in place of LoginSwitchEvery: nothing
// runs on the account, so a reading every five minutes told nothing new
// and asked chatgpt.com 288 times a day (dludream on Discord). Requests
// magpie sends on the account keep its windows current from what each
// reply says (NoteCodexLimits), and a session written to again has the
// next look read it at once (codexDue).
const (
	IdleAfter     = 30 * time.Minute
	IdleLookEvery = 30 * time.Minute
)

// SpentShare is the share of an allowance past which an account is all
// but used up: Smart routing keeps it for when no other can take a
// request, and the agent signed in to it is signed in to another.
const SpentShare = 98

// BackShare is the share below which the account magpie moved the agent
// off is signed back in to: no longer low, as Smart counts it (the
// gateway's lowShare), so it doesn't go back and forth at the edge.
const BackShare = 90

// SwitchedAgents are the agents whose account magpie moves on.
var SwitchedAgents = []string{"codex", "claude"}

// RoomMargin is how much more room (roomLeft) an account past its line
// needs than the one the agent is on, past its line too, to be moved to.
const RoomMargin = 1

// LoginReturn is the account magpie signed an agent out of when it was
// spent (Back), and the one it signed it in to (To): while the agent is
// still on To, Back is signed in again once it has room.
type LoginReturn struct {
	Back string `json:"back"`
	To   string `json:"to"`
}

var LoginReturnsMu sync.Mutex

// WasUsedUp is whether the account Codex is signed in to was out
// (CodexUsedUp) at the last look.
var WasUsedUp atomic.Bool

// NoteCodexUsedUp tells the agents' files when the account Codex is signed
// in to runs out (CodexUsedUp: of its allowance and its credits), or has
// room again: the Codex app sends nothing at all for an account that is
// out, a magpie model's turn included, so the agent package then makes
// magpie Codex's provider, and puts it back beside the sign-in after
// (#540). Only a change is told: from the last look's answer, or from
// known, what CodexUsedUpKnown said before this look read again, which
// is what the sync last went by. Codex signed in by hand to an account
// whose kept reading said held made magpie its provider at that sync,
// and the look's fresh "room" was the same as its last answer (for the
// account Codex was on before), so nothing told the sync again.
func NoteCodexUsedUp(known, now bool) {
	if WasUsedUp.Swap(now) != now || known != now {
		catalog.Touched()
	}
}

// AppLeftRestarted is the app-server left on an account that
// restartCodexAppLeftOnSpent last had restarted. DaemonMu is held.
var AppLeftRestarted LeftDaemon

// FirstSignInLook is when KeepOnAnAccountWithRoom first looks. A var so
// tests can say.
var FirstSignInLook = time.Minute

// SignInsLooked is told after each of KeepOnAnAccountWithRoom's looks,
// whether it was a full one. A var so tests can wait on it.
var SignInsLooked = func(full bool) {}
