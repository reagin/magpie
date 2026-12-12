package gateway

import (
	"encoding/json"

	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/websearch"
	"github.com/yetone/magpie/internal/gateway/wire"
)

// A page magpie's web_fetch read for the model in a Claude subscription's
// search turn (search_fetch.go, #9030) was told to nobody: the fetch runs
// in the gateway, so a turn that only read pages showed its client no card
// at all (ab18x on Discord). An Anthropic client is told it as Anthropic's
// own web_fetch tells it: a server_tool_use block named web_fetch with the
// URL, then a web_fetch_tool_result with the page read (its title, the URL
// it was read from and the start of its text, not the page) or the
// error_code of a fetch that failed. Every other client is told nothing,
// as before.
//
// The client sends both blocks back in its history. Read into a request
// (readAdvised) they are nothing, as magpie's web_search card is, so the
// Claude subscription and every translated upstream never see them. A
// Messages upstream given the client's body as it came (an Anthropic API
// key, a relay) never offered web_fetch and never ran this call, so both
// blocks are taken out of it first (ownCardsOut). Their ids carry
// websearch.FetchCardMark, which none of Anthropic's own srvtoolu_ ids do, so a
// real web_fetch of Anthropic's in the same history goes on as it came.

// fetchCardID is a new web_fetch card's id.
func fetchCardID() string { return websearch.FetchCardMark + wire.NewID() }

// fetchCardEvent is the card of the web_fetch a asked, which answered got
// or failed with err.
func fetchCardEvent(a fetchArgs, got string, err error) ir.Event {
	ev := ir.Event{Kind: ir.KFetch, Text: fetchCardInput(a)}
	if err != nil {
		ev.Code = websearch.FetchErrorCode(a.URL, err)
		return ev
	}
	ev.Hits = []ir.Hit{websearch.FetchCardHit(a.URL, got)}
	return ev
}

// fetchCardInput is the input a web_fetch card shows, as JSON: the URL,
// and the offset and max_chars that picked the piece read when the model
// gave them, so the cards of a long page read in pieces are told apart
// (ab18x on Discord), not one fetch shown again and again.
func fetchCardInput(a fetchArgs) string {
	in := struct {
		URL      string `json:"url"`
		Offset   int    `json:"offset,omitempty"`
		MaxChars int    `json:"max_chars,omitempty"`
	}{a.URL, a.Offset, a.MaxChars}
	b, _ := json.Marshal(in)
	return string(b)
}

// fetchCallBlock is the server_tool_use block of a web_fetch card: with
// its input (fetchCardInput's JSON) when full, or {} for a stream, which
// tells the input in an input_json_delta after it.
func fetchCallBlock(id, input string, full bool) map[string]any {
	var in any = map[string]any{}
	if full && json.Valid([]byte(input)) {
		in = json.RawMessage(input)
	}
	return map[string]any{"type": "server_tool_use", "id": id, "name": fetchMCPTool, "input": in}
}

// A client that replays server tool blocks only to Anthropic's own host
// (Kelivo 1.3.9's claude_history.dart, through a relay such as new-api)
// sends a card back as a call of its own: a tool_use with the card's id
// and name, then a user tool_result with the card's content cut to 4000
// characters (ab18x on Discord). Read as the client's own call, it was a
// history no run of the Claude subscription had had, so a new Claude Code
// started from the transcript with only the cut cards, and every
// translated upstream was told a call of a tool it was never offered.
// The pair is nothing, as the card it was is (ownCardCall, readAdvised,
// ownCardsOut). The advisor's call is never one: its ids are srvtoolu_
// too (advisor_serve.go), and it is magpie's tool the model calls.

// ownCardCall says a client tool_use named name with id is a card magpie
// showed, sent back as the client's own call.
func ownCardCall(name, id string) bool {
	return name != advisorTool && websearch.OwnCardID(id)
}

// ownCardsOut is a Messages request, relayed as the client wrote it,
// without the cards magpie gave it, which no upstream ran or was offered:
// a server_tool_use (never the advisor's), web_search_tool_result or
// web_fetch_tool_result block of an websearch.OwnCardID id, and a card sent back as
// a client call (ownCardCall) with the tool_result answering it. A body
// with none comes back byte for byte, and a message with none as it came;
// a message left with nothing goes.
func ownCardsOut(body []byte) []byte {
	gone := map[string]bool{} // the cards sent back as calls
	return websearch.DropSrvBlocks(body, func(bl websearch.SrvBlock) bool {
		switch bl.Type {
		case "server_tool_use", "tool_use":
			if !ownCardCall(bl.Name, bl.ID) {
				return false
			}
			if bl.Type == "tool_use" {
				gone[bl.ID] = true
			}
			return true
		case "web_search_tool_result", "web_fetch_tool_result":
			return websearch.OwnCardID(bl.ToolUseID)
		case "tool_result":
			return gone[bl.ToolUseID]
		}
		return false
	})
}
