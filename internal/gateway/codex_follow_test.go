package gateway

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/codex"
)

// codexFollowSetup is Codex signed in to ChatGPT, its conversation put on
// a relay's model (third/gpt-6-astra) through magpie, and Codex's config
// naming no model for its subagents or memories unless set says so.
func codexFollowSetup(t *testing.T) (*chatgptSeen, *relayOfChatGPT, *Server) {
	t.Helper()
	up := codexSubagentSetup(t)
	relay := relayOn(t, "third")
	s := serverOf(t)
	if rec := codexSubTurn(s, "third/gpt-6-astra", "lead-1", "", leadAsk); rec.Code != 200 {
		t.Fatalf("lead: %d %s", rec.Code, rec.Body.String())
	}
	return up, relay, s
}

// codexSide is one of Codex's side calls of kind on one of its own models.
func codexSide(t *testing.T, s *Server, kind, input string) {
	t.Helper()
	if rec := codexAsks(s, "gpt-5.5", kind, input); rec.Code != 200 {
		t.Fatalf("%s: %d %s", kind, rec.Code, rec.Body.String())
	}
}

// mengxiao on Discord: Codex's subagent model left "Same as the lead" in
// magpie, the user asked the lead for a subagent on GPT-6.1 Terra, and
// magpie put it on the lead's model all the same. Codex starts a spawn
// that names no model on its lead's, so a subagent asking for one of
// Codex's own models under a lead on magpie's was named that model: it
// goes on it, through the ChatGPT sign-in, and the trace marks no move.
func TestCodexSubagentKeepsTheModelItWasNamed(t *testing.T) {
	up, relay, s := codexFollowSetup(t)
	codexSide(t, s, "collab_spawn", plainTask)
	if got := up.asked(); len(got) != 1 || got[0] != "gpt-5.5" {
		t.Fatalf("ChatGPT was asked for %v", got)
	}
	if reqs := relay.requests(); len(reqs) != 1 {
		t.Fatalf("the relay got %d requests: %v", len(reqs), reqs)
	}
	if r := lastRoute(s); r.Subagent != nil {
		t.Fatalf("trace: model %q subagent %+v", r.Model, r.Subagent)
	}
}

// A model Codex's config names for them is the user's own pick: the side
// calls go as Codex sent them.
func TestCodexSideCallsKeepTheConfigsModel(t *testing.T) {
	up, relay, s := codexFollowSetup(t)
	codexSide(t, s, "collab_spawn", plainTask)
	codexSide(t, s, "memgen", leadAsk)
	if got := up.asked(); len(got) != 2 || got[0] != "gpt-5.5" || got[1] != "gpt-5.5" {
		t.Fatalf("ChatGPT was asked for %v", got)
	}
	if reqs := relay.requests(); len(reqs) != 1 {
		t.Fatalf("the relay got %d requests", len(reqs))
	}
}

// A conversation on Codex's own model, and a task the ChatGPT backend
// sealed (which opens on a ChatGPT account alone), stay on ChatGPT.
func TestCodexSideCallsStayOnChatGPT(t *testing.T) {
	up := codexSubagentSetup(t)
	relay := relayOn(t, "third")
	s := serverOf(t)
	codexSide(t, s, "", leadAsk)
	codexSide(t, s, "collab_spawn", plainTask)
	if got := up.asked(); len(got) != 2 {
		t.Fatalf("ChatGPT was asked for %v", got)
	}
	if rec := codexSubTurn(s, "third/gpt-6-astra", "lead-1", "", leadAsk); rec.Code != 200 {
		t.Fatalf("lead: %d", rec.Code)
	}
	codexSide(t, s, "collab_spawn", sealedTaskFernet)
	if got := up.asked(); len(got) != 3 || got[2] != "gpt-5.5" {
		t.Fatalf("ChatGPT was asked for %v", got)
	}
	if reqs := relay.requests(); len(reqs) != 1 {
		t.Fatalf("the relay got %d requests", len(reqs))
	}
}

// codexAppSide is one of the Codex app's hidden side turns of a thread
// (source: thread_title, thread_description, composer_predictions), asked
// on one of Codex's own models as the app asks for them.
func codexAppSide(t *testing.T, s *Server, source, session string) {
	t.Helper()
	body := `{"model":"gpt-6-luna","stream":true,"input":[` + leadAsk + `]}`
	req := httptest.NewRequest("POST", codex.Path+"/responses", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer chatgpt-token")
	req.Header.Set("chatgpt-account-id", "acct-1")
	req.Header.Set("session_id", session)
	req.Header.Set("x-codex-turn-metadata", `{"thread_source":"`+source+`"}`)
	s.Handler().ServeHTTP(httptest.NewRecorder(), req)
}

// codexOwnCall is a request Codex with magpie as its provider sends to
// /v1/responses on model, in the thread session: a turn of its own
// (source "") or one of the app's side turns.
func codexOwnCall(t *testing.T, s *Server, model, session, source string) {
	t.Helper()
	req := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"`+model+`","stream":true,"input":[`+leadAsk+`]}`))
	req.Header.Set("Authorization", "Bearer "+TokenFor("codex"))
	req.Header.Set("session_id", session)
	if source != "" {
		req.Header.Set("x-codex-turn-metadata", `{"thread_source":"`+source+`"}`)
	}
	s.Handler().ServeHTTP(httptest.NewRecorder(), req)
}

// codexSideAsk is one of Codex's side calls on one of its own models, with
// the headers Codex sends for it.
func codexSideAsk(s *Server, model string, h map[string]string) {
	body := `{"model":"` + model + `","stream":true,"input":[` + leadAsk + `]}`
	req := httptest.NewRequest("POST", codex.Path+"/responses", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer chatgpt-token")
	req.Header.Set("chatgpt-account-id", "acct-1")
	req.Header.Set("User-Agent", "codex_cli_rs/0.159.0 (Mac OS 26.2.0; arm64)")
	for k, v := range h {
		req.Header.Set(k, v)
	}
	s.Handler().ServeHTTP(httptest.NewRecorder(), req)
}

// beforeTheTurn runs side, then turn once side is waiting for a turn or has
// been answered (on the old code a memory call never waits, and is
// answered first), and waits for side to finish.
func beforeTheTurn(t *testing.T, s *Server, side, turn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		side()
	}()
	for waiting := false; !waiting; {
		select {
		case <-done:
			waiting = true
		default:
			s.codexLeads.mu.Lock()
			waiting = s.codexLeads.next != nil
			s.codexLeads.mu.Unlock()
			if !waiting {
				time.Sleep(time.Millisecond)
			}
		}
	}
	turn()
	<-done
}

// Codex with magpie as its provider asks for its memories on a model of
// its own by its bare name (codexMemoryStandIn): the one that beats the
// first turn after a switch goes on the model switched to, not on the
// last turn's.
func TestCodexMemoryStandInFollowsTheSwitch(t *testing.T) {
	fresh(t)
	old, switched := relayOn(t, "third"), relayOn(t, "fourth")
	wasFresh, wasWait := codex.SideFresh, codex.SideWait
	codex.SideFresh, codex.SideWait = 0, time.Minute
	t.Cleanup(func() { codex.SideFresh, codex.SideWait = wasFresh, wasWait })
	s := serverOf(t)
	if rec := codexCall(t, s, "third/gpt-6-astra", ""); rec.Code != 200 {
		t.Fatalf("the old turn: %d %s", rec.Code, rec.Body.String())
	}
	beforeTheTurn(t, s, func() {
		if rec := codexCall(t, s, "gpt-5.6-luna", "memory_consolidation"); rec.Code != 200 {
			t.Errorf("memory: %d %s", rec.Code, rec.Body.String())
		}
	}, func() {
		if rec := codexCall(t, s, "fourth/gpt-6-astra", ""); rec.Code != 200 {
			t.Errorf("the switched turn: %d %s", rec.Code, rec.Body.String())
		}
	})
	if reqs := old.requests(); len(reqs) != 1 {
		t.Fatalf("the model switched from got %d requests", len(reqs))
	}
	if reqs := switched.requests(); len(reqs) != 2 {
		t.Fatalf("the model switched to got %d requests, want the turn and the memory", len(reqs))
	}
}
