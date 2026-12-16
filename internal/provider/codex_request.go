package provider

import (
	"context"
	"net/http"
	"strings"

	"github.com/yetone/magpie/internal/provider/codex"
)

// A ChatGPT account's requests are made the way Codex CLI makes them, as
// Alma's Codex plugin does: the backend serves Codex's clients, and gates
// its newest models on a User-Agent that names one — without it
// /codex/responses answers 404 "Model not found" for a model its own
// /codex/models lists.

// codexSign authenticates a request to the ChatGPT backend with the
// tokens token hands out, and says it comes from the Codex client whose
// turn it is (keepCodexClient), else from the one set in Settings, Codex
// CLI by default.
func codexSign(token func(context.Context) (tok, accountID string, err error)) func(context.Context, *http.Request, []byte) error {
	return func(ctx context.Context, req *http.Request, body []byte) error {
		tok, accountID, err := token(ctx)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		if accountID != "" {
			req.Header.Set("chatgpt-account-id", accountID)
		}
		req.Header.Set("OpenAI-Beta", "responses=experimental")
		// the version and the User-Agent name one Codex, never older than
		// the client whose request this is (its version header, relayed)
		ver := newerVersion(codexVersion(), req.Header.Get("version"))
		req.Header.Set("version", ver)
		if !keepCodexClient(req.Header, ver) {
			codexClientHeaders(req.Header, ver)
		}
		// Dictation carries multipart audio and asks for a JSON transcript.
		if body == nil || strings.HasPrefix(req.Header.Get("Content-Type"), "multipart/form-data;") {
			return nil
		}
		req.Header.Set("Accept", "text/event-stream")
		codex.SessionHeaders(req.Header, body)
		if strings.HasSuffix(req.URL.Path, "/responses") {
			codex.RoutingHint(req.Header, body)
		}
		return nil
	}
}

// codexClientHeaders are what every request Codex CLI makes carries,
// whatever it is for: its originator and its User-Agent, naming Codex of
// version ver (codex-rs login/src/auth/default_client.rs default_headers,
// which its token refresh, its /wham reads and its model requests are all
// sent with). The ChatGPT account's own calls that aren't a model's
// (/wham/usage, the reset credits, the token refresh) went with Go's
// User-Agent and no originator, unlike any request Codex makes.
//
// Which Codex that is is settings.CodexClient's: Codex CLI by default, the
// Codex app when the user chose it (ouhthuo on X: the backend routes some
// models by the client's originator).
func codexClientHeaders(h http.Header, ver string) {
	if CodexClient() == "desktop" {
		h.Set("originator", codex.DesktopOriginator)
		h.Set("User-Agent", codex.DesktopUserAgent(ver))
		return
	}
	h.Set("originator", "codex_cli_rs")
	h.Set("User-Agent", codex.UserAgent(ver))
}

// keepCodexClient keeps the originator and User-Agent of the Codex client
// whose turn h carries (CodexOwnClient), its version in the User-Agent
// made ver, the version header's; false, and nothing changed, when the
// user chose a client in Settings or the turn names none of Codex's.
//
// AdamLin on Discord: the Codex app's turns on gpt-6.2-sol at max, through
// magpie's four ChatGPT accounts, ended on 529 server_is_overloaded, and
// never with the app talking to ChatGPT itself. Through the accounts they
// went out as codex_cli_rs, magpie's default, where the app says "Codex
// Desktop", and the backend routes some models by the originator
// (35aaaa4b9, ouhthuo on X). A turn relayed as it came to the app's own
// sign-in kept the app's name; one magpie's accounts served did not.
func keepCodexClient(h http.Header, ver string) bool {
	if CodexClient() != "" {
		return false
	}
	o := strings.TrimSpace(h.Get("originator"))
	ua := h.Get("User-Agent")
	if !codex.OwnClient(o, ua) {
		return false
	}
	rest := ua[len(o)+1:]
	m := claudeSemverRE.FindStringIndex(rest)
	if m == nil || m[0] != 0 {
		return false
	}
	end := m[1] // past a pre-release's tag too (0.174.0-alpha.2)
	for end < len(rest) && rest[end] != ' ' {
		end++
	}
	h.Set("originator", o)
	h.Set("User-Agent", o+"/"+ver+rest[end:])
	return true
}

// codexAccountHeaders are the headers of a call Codex makes about the
// ChatGPT account (its /wham reads): the account it is about and
// codexClientHeaders. Codex sends no version header with them.
func codexAccountHeaders(accountID string) map[string]string {
	h := http.Header{}
	codexClientHeaders(h, codexVersion())
	m := map[string]string{"chatgpt-account-id": accountID}
	for k := range h {
		m[k] = h.Get(k)
	}
	return m
}

// The ChatGPT backend turns away a request whose input replays a web search
// (a web_search_call item) without the web_search tool among its tools: HTTP
// 200, then only an error event, "response protection is unavailable"
// (#1270). Codex's turns declare the tool when search is on, but not every
// request carrying the conversation does: a compaction Codex makes on its
// own for a custom provider (tools: []), magpie's summary request for a
// compaction_trigger, a thread's description, a turn with function tools
// alone. Each failed so on a real account, and each went through once the
// tool was declared. The tool declared is the cached-only one, which
// fetches nothing live; a request that offered no tools gets tool_choice
// "none", so it still calls none.
