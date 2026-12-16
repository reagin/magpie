package gateway

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend"
	"github.com/yetone/magpie/internal/gateway/backend/claude"
)

// claudeTUI says whether a run is Claude Code's interactive mode, as a
// person runs it (claudetui), rather than -p: the plan counts a -p
// request, its entrypoint sdk-cli, at about twice the interactive mode's
// (anthropics/claude-code#97074), and a -p run starts without the
// interactive mode's cache. On unless the user turned it off
// (ClaudePrintMode), on macOS, Linux and Windows, Claude Code in WSL too
// (its home known, so its transcripts are found); not for what only -p
// takes: safeguards and a client's cache marks (control requests and an
// extra body), a JSON schema, and images by URL. With it on, such a run is
// refused (startRun), never made -p. A first message of any length is
// pasted (a 3MB paste was taken in 35s, a 500KB one answered whole).
// The code is claudePrint's, for the provider editor's last run
// (ClaudeMode.Last).
func claudeTUI(req *Request, binary claude.CLI) (bool, string) {
	code, why := claudePrint(req, binary)
	if why != "" && code != "no-shim" {
		log.Printf("claude: not the interactive mode: %s", why)
	}
	return why == "", code
}

// claudePrintWhy is why a run is -p, "" when it is the interactive mode.
func claudePrintWhy(req *Request, binary claude.CLI) string {
	_, why := claudePrint(req, binary)
	return why
}

// claudePrint is claudePrintWhy with a code the GUI names it by.
func claudePrint(req *Request, binary claude.CLI) (code, why string) {
	if code, why := claude.MachineWhy(binary); why != "" {
		return code, why
	}
	for _, c := range []struct {
		is        bool
		code, why string
	}{
		{claude.URLImages(req.Messages) > 0, "image", "an image known by its URL"},
		{req.tuiRefused, claude.ThirdPartyCode, "Anthropic refused this agent's system prompt in the interactive mode as a third-party app's"},
		{req.unpasted, claude.UnpastedCode, "Claude Code's interactive mode here didn't take this message, or an image pasted into it; the plan counts a -p run at about twice the interactive mode's, and it starts without the interactive run's cache"},
		{req.clientCache.KeptAsPrint(), claude.CacheMarksCode, fmt.Sprintf("the client's cache marks keep %dKB of history, which a fresh interactive run writes again each call", markedHistory(req)>>10)},
	} {
		if c.is {
			return c.code, c.why
		}
	}
	return "", ""
}

// setSafeguards updates the caller's safety context and opted-in cache tail.
// It does not change the VPS's permission state.
// A CLI unable to acknowledge the update is discarded by the caller; its old
// context must never be used for another turn. The client's approval still
// decides whether the tool runs, including a server verdict that is unavailable.
func (r *subscriptionRun) setSafeguards(req *Request) error {
	r.settingsMu.Lock()
	defer r.settingsMu.Unlock()
	tail := req.cacheTail()
	if r.tui {
		tail = "" // its own marks, not the client's (startRun)
	}
	if r.clientMarks != (req.clientCache != nil) || !r.cachePrefix.Accepts(tail) {
		return errors.New("client cache marks changed; restart Claude Code")
	}
	if r.cacheTail == tail && bytes.Equal(r.safeguards, req.Safeguards) && (len(req.Safeguards) == 0 || r.safeguardBeta == req.SafeguardBeta) {
		return nil
	}
	if len(req.Safeguards) > 0 && r.safeguardBeta != req.SafeguardBeta {
		return errors.New("safety beta changed; restart Claude Code")
	}
	if r.tui {
		// Its tap puts the guard file's safeguards in each request it
		// makes from now on, as Claude Code would with them in its
		// environment, once it has seen a request to put them in
		// (guardLive): the run goes on, its cache too, and upstream is
		// sent this turn's classifier context whole (#4804).
		if len(req.Safeguards) > 0 && r.guardLive() {
			if err := r.tellGuard(req.Safeguards, r.effort); err != nil {
				return fmt.Errorf("the turn's safeguards could not be handed to Claude Code (%v); restart it", err)
			}
			r.safeguards = bytes.Clone(req.Safeguards)
			return nil
		}
		// A Claude Code without the tap read them as it started
		// (startRun), and reads them no more. Its classifier context
		// changes on nearly every request in parts of its own (the tool
		// ids of the turns before, git status, system-reminder ids):
		// restarting for those started a new run for every tool round
		// and every turn, each one writing the whole conversation to the
		// cache again, and one message of xybio's spent a Pro account's
		// 5-hour window. Such a run goes on with what it started with
		// unless a part that says what the user allows changed.
		if bytes.Equal(claude.SafeguardsKept(r.safeguards), claude.SafeguardsKept(req.Safeguards)) {
			return nil
		}
		return errors.New("safeguards changed; restart Claude Code's interactive mode")
	}
	err := r.cliControl(map[string]any{"subtype": "apply_flag_settings", "settings": map[string]any{
		"env": map[string]string{"CLAUDE_CODE_EXTRA_BODY": claude.ExtraBody(req.Safeguards, tail)}}})
	if err == nil {
		r.cacheTail = tail
		r.safeguards = bytes.Clone(req.Safeguards)
	}
	return err
}

// guardLive is whether the run's tap puts the guard file's safeguards in
// Claude Code's requests: it said so (<guard>.live) at the first one.
func (r *subscriptionRun) guardLive() bool {
	if r.guard == "" {
		return false
	}
	_, err := os.Stat(r.guard + ".live")
	return err == nil
}

// tellGuard writes the interactive run's guard file for safeguards and
// effort, the run's own once it is written; settingsMu is held.
func (r *subscriptionRun) tellGuard(safeguards json.RawMessage, effort string) error {
	if effort == r.ownEffort {
		effort = ""
	}
	return claude.WriteGuard(r.guard, claude.GuardBody(safeguards, effort))
}

// wantTUI is whether req's run is to be the interactive mode: it is on,
// and Anthropic hasn't refused req's agent's prompt there (tuiRefused).
// A -p run made for such a prompt goes on with its turns, as a -p run
// from before the interactive mode was turned on doesn't.
func wantTUI(req *Request) bool {
	return claude.TUIOn() && !req.tuiRefused && !req.unpasted && !req.clientCache.KeptAsPrint()
}

// claudeNotTUIWhy is why a run isn't the interactive mode.
func claudeNotTUIWhy(req *Request, binary claude.CLI) string {
	if why := claudePrintWhy(req, binary); why != "" {
		return why
	}
	return "the interactive mode can't run here"
}

// setEffort tells the run's Claude Code to think at effort from its next
// turn, as its SDK's applyFlagSettings does: a control request, answered
// with a control_response its output is read past.
func (r *subscriptionRun) setEffort(effort string) error {
	line, _ := json.Marshal(map[string]any{"type": "control_request", "request_id": "effort-" + backend.RandomToken()[:12],
		"request": map[string]any{"subtype": "apply_flag_settings", "settings": map[string]any{"effortLevel": effort}}})
	if err := r.tell(line); err != nil {
		return err
	}
	r.effort = effort
	return nil
}

// setTUIEffort has the interactive run think at effort from its next
// turn: its tap asks each main request at it (claude.GuardBody), as Claude Code
// itself does after a person types /effort, which the run can't do: that
// saves the level as the user's default for new sessions, in the folder
// of the account the run is signed in to, where only 'max' is the
// session's alone (2.1.318). Claude Code's own level, "", can't be asked
// in place of another, and a Claude Code without the tap (guardLive) is
// asked at its --effort only: such a run is let go, and one at the new
// effort started. On the real 2.1.318 (Haiku 5.5) the turn after one
// asked at high instead of medium read the whole conversation from the
// cache (55,392 tokens read, 41 written).
func (r *subscriptionRun) setTUIEffort(effort string) error {
	if effort == "" && r.ownEffort != "" {
		return errors.New("its effort is set at its start, and the next turn asks Claude Code's own")
	}
	if !r.guardLive() {
		return errors.New("its effort is set at its start, its Claude Code has no tap to ask another, and the next turn does")
	}
	r.settingsMu.Lock()
	defer r.settingsMu.Unlock()
	if err := r.tellGuard(r.safeguards, effort); err != nil {
		return fmt.Errorf("the next turn's effort could not be handed to Claude Code: %v", err)
	}
	r.effort = effort
	return nil
}

// redoable is whether relay hands an interactive-mode turn's refusal,
// code and msg, back as claude.RedoAsPrint: Anthropic's third-party refusal, the
// user's interactive mode still on (Off, every run is -p already), and the
// client still waiting.
//
// So is a message the interactive mode didn't take (claude.UnpastedSaid): an
// image whose pasted path Claude Code left as words, as a console that
// doesn't pass pasting through leaves it, or a block it doesn't paste.
// claude -p is sent the message whole.
func redoable(r *http.Request, name string, req *Request, code int, msg string) bool {
	return req.interactive && !req.tuiRefused && !req.unpasted && (claude.ThirdPartySaid(name, code, msg) || claude.UnpastedSaid(name, msg)) &&
		claude.TUIOn() && r.Context().Err() == nil
}

// asUnpasted makes req's run claude -p for a message the interactive mode
// didn't take (claude.UnpastedCode).
func asUnpasted(req *Request) {
	req.unpasted = true
	if req.clientCache != nil {
		req.clientCache.Print = true
	}
}

// keepsPrint is whether the run is claude -p for a message the interactive
// mode didn't take, and so goes on with its conversation's turns as -p.
func (r *subscriptionRun) keepsPrint() bool {
	return !r.tui && r.unpasted
}

// imagesUnpasted is whether this machine's interactive Claude Code didn't
// take an image pasted into it within claude.UnpastedFor.
func (b *subscriptionBridge) imagesUnpasted() bool {
	at := b.unpasted.Load()
	return at != 0 && time.Since(time.Unix(0, at)) < claude.UnpastedFor
}

// thirdPartyKey is req's agent's system prompt's fingerprint, "" when it
// has none: what the interactive mode was refused for is the prompt,
// judged as a whole (#4503), not the account or the conversation.
func thirdPartyKey(req *Request) string {
	sys := strings.TrimSpace(claude.WithoutBillingHeader(req.System))
	if sys == "" {
		return ""
	}
	if len(sys) > claude.ThirdPartyKeyLen {
		sys = sys[:claude.ThirdPartyKeyLen]
	}
	sum := sha256.Sum256([]byte(sys))
	return hex.EncodeToString(sum[:])
}

// refusedTUI keeps that Anthropic refused req's agent's prompt in the
// interactive mode, for its next turns to run as claude -p (tuiRefused).
func (b *subscriptionBridge) refusedTUI(req *Request) {
	key := thirdPartyKey(req)
	if key == "" {
		return
	}
	now := time.Now()
	b.thirdParty.Range(func(k, v any) bool {
		if now.Sub(v.(time.Time)) >= claude.ThirdPartyFor {
			b.thirdParty.Delete(k)
		}
		return true
	})
	b.thirdParty.Store(key, now)
}

// tuiRefused is whether Anthropic refused req's agent's prompt in the
// interactive mode within claude.ThirdPartyFor.
func (b *subscriptionBridge) tuiRefused(req *Request) bool {
	key := thirdPartyKey(req)
	if key == "" {
		return false
	}
	at, ok := b.thirdParty.Load(key)
	return ok && time.Since(at.(time.Time)) < claude.ThirdPartyFor
}
