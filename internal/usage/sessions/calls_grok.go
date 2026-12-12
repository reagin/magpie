package sessions

import (
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// Grok Build's own calls (#4423, liubing0806: its direct calls to x.ai
// never reached Usage) — read from the same updates.jsonl the Sessions
// page reads (parseGrok), each turn_completed's usage a call per model in
// modelUsage, on that model's own counts (grok.Usage.tokens: input without
// what the cache held). An empty modelUsage is the session's model
// (current_model_id, else "grok"). The turn's time is the line's. A
// subagent's turns are in its own folder, a call of its own session. A
// fork counts the lines written from its created_at on: what it copied
// from its source is older, and was counted where it was first written.
//
// A turn asked through magpie's gateway is the gateway's to count, and is
// left out here. Matching it to the gateway's records can't be relied on:
// a turn_completed sums every request of the turn per model (modelCalls 4
// on a real one, 7 and 17 in liubing0806's), the gateway logs each request,
// and the model the sum is keyed by is the one the reply named
// (moonshotai/Kimi-K3 for a turn asked on magpie's group/auto-kimi-k3), so
// gatewayMatches would leave such a turn in Local session beside the
// gateway's own rows. Which model a turn was asked on is in its prompt's
// user_message_chunk (_meta.modelId: "group/auto-kimi-k3" for the
// [model."magpie/group/auto-kimi-k3"] table magpie writes in config.toml,
// "grok-4.7" for Grok's own), so a turn is the gateway's when that model
// is one of magpie's tables (grokGateway). Anything not told apart that
// way still goes through gatewayMatches as the others' calls do.
//
// Grok Build only appends to updates.jsonl, a line an event, so a file
// that grew is read on from where the last read left off
// (lineCallReaders).

// grokCallFiles are the session files Sessions lists for Grok Build
// (grokFiles): one updates.jsonl per session folder, beside its
// summary.json.
func grokCallFiles() []store.File { return grokFiles() }
