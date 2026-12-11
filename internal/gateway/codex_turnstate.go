package gateway

import (
	"net/http"
)

// x-codex-turn-state is the ChatGPT backend's routing of a turn: the first
// reply of a turn says it, and Codex sends it back on every later request
// of that turn (each tool call's result), which the backend then serves
// as the same turn. Sent without it, each request of the turn was a new
// one there, admitted again (legeling567 on X: 529s, "high load", on Astra
// with three Pro accounts in magpie, none with Codex's own sign-in).
//
// Through the pool Codex never hears the state (the reply is the pool's),
// and on its socket it continues a turn by previous_response_id with no
// state at all, so magpie keeps it: the state the account's reply said
// for a turn (client_metadata's thread and turn_id) goes with that turn's
// later requests to that account. The state is one account's: another
// account gets the turn without it, as a new turn there. A state Codex
// sends itself goes on only to the account whose reply said it.

// codexTurnOf is the turn a Codex request is of, "" when it doesn't say.
func codexTurnOf(in http.Header, body []byte) string {
	m := requestSessionMetadata(in, body)
	if m.Turn == "" {
		return ""
	}
	return m.Thread + "\x00" + m.Turn
}
