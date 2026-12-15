package claude

import "time"

// A run that ends during a turn keeps its session on disk a while after
// (#6528): the run waited on the client's AskUserQuestion past runTimeout,
// or its client went away mid-reply and the turn couldn't be taken back
// (letGo). Its Claude Code is gone, and the results or the retry that come
// after found no run: each was told the whole conversation by a new Claude
// Code, writing all of it to the cache again (recih: 118K for an answer
// given two minutes late, 305K for two retried sub-agents and their delayed
// AgentSummary). The session as Claude Code wrote it, with where each call
// of the client's tools is in it (lines) and the conversation each reply
// answered, is what a branch is cut from (branch, retryBranch, turnBranch)
// as from a live run's: each takes a copy of its own, so the file is never
// written again, and a later request on the same history (the AgentSummary that
// comes after the retry) branches off it too.
//
// EndedMost is how many ended runs are kept so; EndedLongest how long each
// is, as long as Anthropic's cache keeps what it asked (CacheTTL).
// The gateway stopping writes them to the shelf for its successor
// (keepShelf).
const EndedMost = 16

var EndedLongest = IdleLongest

// EndedRun is when an ended run was kept, and the timer that lets it go.
type EndedRun struct {
	At    time.Time
	Timer *time.Timer
}
