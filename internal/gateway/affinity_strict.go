package gateway

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/provider"
)

// strictKeep is, for a conversation that stays strictly where it is
// (provider.AffinityStrict, #1797), the account that answered it brought
// back when the plan left it out at a usage cap: the cap set on it keeps
// new conversations off it, and one already on it goes on there, up to
// the vendor's own limit. One left out only as it won't spend its credits
// isn't brought back, the user's own setting, and the conversation doesn't
// move either: held is it, for the request to be refused as held. Neither
// for another mode, nor for a conversation nobody has answered yet.
func (s *Server) strictKeep(scope, mode string, in http.Header, body, written []byte, cs []candidate, pl planned) ([]candidate, planned, []Weighed) {
	if mode != provider.AffinityStrict {
		return cs, pl, nil
	}
	st, had, _ := s.strictStick(scope, in, stickKey(scope, in, body), written)
	if !had || time.Since(st.at) > stickKeep || slices.ContainsFunc(cs, st.on) {
		return cs, pl, nil
	}
	// the left's line for c, as it was left out
	leftAt := func(c candidate) int {
		return slices.IndexFunc(pl.left, func(w Weighed) bool {
			return w.ID == c.rest && w.Model == c.model && w.Fixed == c.effort && w.Capped > 0
		})
	}
	var back []candidate
	var order []Weighed
	for _, c := range pl.capped {
		if !st.on(c) {
			continue
		}
		i := leftAt(c)
		if i < 0 {
			continue
		}
		w := pl.left[i]
		w.Unlisted, w.Capped, w.CapBack = false, 0, nil
		w.CapAmount, w.CapCount, w.CapUnit = 0, 0, ""
		w.CapWindow, w.CapOwn, w.CapSpends = "", false, ""
		pl.left = slices.Delete(slices.Clone(pl.left), i, i+1)
		back, order = append(back, c), append(order, w)
	}
	if len(back) > 0 {
		pl.capped = slices.DeleteFunc(slices.Clone(pl.capped), st.on)
		return append(back, cs...), planned{order: append(order, pl.order...), left: pl.left, held: pl.held, capped: pl.capped, routing: pl.routing, grouped: pl.grouped}, nil
	}
	var held []Weighed
	for _, c := range pl.held {
		if !st.on(c) {
			continue
		}
		if i := slices.IndexFunc(pl.left, func(w Weighed) bool { return w.ID == c.rest && w.NoCredits }); i >= 0 {
			held = append(held, pl.left[i])
		}
	}
	if len(held) > 0 {
		// only its own reset, should it spend one by itself, brings it back
		pl.held = slices.DeleteFunc(slices.Clone(pl.held), func(c candidate) bool { return !st.on(c) })
		return nil, planned{order: nil, left: pl.left, held: pl.held, capped: pl.capped, routing: pl.routing, grouped: pl.grouped}, held[:1]
	}
	return cs, pl, nil
}

// strictStick is who answered the conversation key is for, as Stays:
// Strict keeps it, and whether that is the one it is a fork of (forkOf):
// a conversation nobody has answered under its own id that carries the
// history of one answered under another. Claude Code's /branch and
// --fork-session send the conversation so far, the parent's whole history,
// under a new x-claude-code-session-id; routed as a session of its own it
// went to the account the fewest others were on, or routing's first, and
// the session ran on two accounts (galaxy_huage on X). Its history is the
// parent's, read and written in the parent's cache: it goes on there.
// written is the request as the agent wrote it.
func (s *Server) strictStick(scope string, in http.Header, key string, written []byte) (stick, bool, bool) {
	s.sticks.Lock()
	defer s.sticks.Unlock()
	st, had := s.stickOf(key)
	if had && time.Since(st.at) > stickKeep {
		had = false
	}
	if strings.Contains(key, "|agent:") || !sessionNamed(in) {
		// a subagent goes with its lead (withLead); a conversation known
		// by its body's hash is its history's already
		return st, had, false
	}
	hid := historyID(written)
	if hid == "" {
		return st, had, false
	}
	at := scope + "|" + hid
	if had {
		if from, ok := s.sticks.forks[at]; !ok || from == key {
			s.sticks.forks[at] = key
		} else if pst, ok := s.stickOf(from); !ok || time.Since(pst.at) > stickKeep {
			s.sticks.forks[at] = key // the one it was is gone
		}
		if len(s.sticks.forks) > 4096 {
			for h, k := range s.sticks.forks {
				if pst, ok := s.sticks.m[k]; !ok || time.Since(pst.at) > stickKeep {
					delete(s.sticks.forks, h)
				}
			}
		}
		return st, had, false
	}
	from, ok := s.sticks.forks[at]
	if !ok || from == key {
		return st, had, false
	}
	pst, ok := s.stickOf(from)
	if !ok || time.Since(pst.at) > stickKeep {
		return st, had, false
	}
	return pst, true, true
}

// strictCounts keeps of cs, a token count's keys or accounts, the one a
// conversation kept strictly is on (strictStick), nobody where that one
// isn't among them: the count is then the local estimate. A conversation
// nobody has answered is counted as before.
func (s *Server) strictCounts(scope string, in http.Header, body []byte, cs []candidate) []candidate {
	st, had, _ := s.strictStick(scope, in, stickKey(scope, in, body), nil)
	if !had {
		return cs
	}
	return slices.DeleteFunc(cs, func(c candidate) bool { return !st.on(c) })
}

// pinOf is the account p names on another magpie by its own
// X-Magpie-Account header (a Remote Magpie provider added once per
// account there), "" where it names none.
func pinOf(p provider.Provider) string {
	for k, v := range p.Headers {
		if http.CanonicalHeaderKey(k) == AccountHeader {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// pinned is whether c names the account st was answered on, as far as
// its X-Magpie-Account header says: a member pinned to another account
// since is that account gone under Stays: Strict, not the same one
// (Anifalak on Discord: a key's member re-pinned from an expired account
// went on with its conversations on the new one). A stick kept before
// the pin was, or a member pinning none, is judged by its key alone.
func (st stick) pinned(c candidate) bool { return st.pin == "" || pinOf(c.p) == st.pin }

// on is whether c is the key or account st, a conversation kept strictly,
// is on: the same vendor (sameVendor), pinned to the same account.
func (st stick) on(c candidate) bool { return c.sameVendor(st.who, st.model) && st.pinned(c) }

// goneError is what the agent is told when a conversation a group keeps
// strictly, set to be refused once its key or account is gone
// (provider.Group.NoReroute), comes back to a group without it.
func goneError(group string, a *Affinity) string {
	who := provider.RestShown(a.Last)
	if a.pin != "" {
		who += " (" + AccountHeader + ": " + a.pin + ")"
	}
	return "This conversation stays on " + who + " (Stays: Strict), which is no longer in " + group +
		": switched off, deleted, taken out of the group, or pinned to another account. magpie doesn't move the conversation to another account, as the group is set to refuse it. Start a new conversation to go on; a new one is routed as usual."
}

// historyID is the hash of how a conversation's history begins: its turns
// up to and through the first that isn't the user's (an answer, a call, a
// reasoning item), the agent's own system or developer messages passed
// over, each read as writeOpening reads it (no cache mark, a content of one
// text part as its text). It names a conversation that has been answered
// at least once, whoever sends it on: two conversations that open with the
// same words differ by what was answered. "" for one with no answer in it.
func historyID(body []byte) string {
	var m struct {
		Messages json.RawMessage `json:"messages"`
		Input    json.RawMessage `json:"input"`
	}
	if fastjson.DecodeView(body, &m) != nil {
		return ""
	}
	// the turns are walked to the opening's end, not listed whole first
	list := m.Messages
	if !fastjson.HasElements(list) {
		list = m.Input
	}
	if !fastjson.HasElements(list) {
		return ""
	}
	h := sha256.New()
	w := bufio.NewWriterSize(h, 512)
	n, id := 0, ""
	fastjson.EachElement(list, func(it []byte) bool {
		var r struct {
			Role string `json:"role"`
		}
		if fastjson.DecodeView(it, &r) != nil {
			return false
		}
		if r.Role == "system" || r.Role == "developer" {
			return true
		}
		if n > 0 {
			w.WriteByte('\n')
		}
		n++
		writeOpening(w, it)
		if r.Role != "user" {
			if n > 1 { // with n 1, a history cut by its client: no opening to name
				w.Flush()
				id = "magpie-history-" + hex.EncodeToString(h.Sum(nil)[:12])
			}
			return false
		}
		return true
	})
	return id
}

// strictOnly leaves of cs, for a conversation kept strictly, the key or
// account cs[at] alone: first as it answered, then its other models a
// group has on it, which a rule may still pick between. Nobody else is
// asked, nor a reset spent elsewhere: its error is the agent's.
func strictOnly(cs []candidate, pl planned, at int) ([]candidate, planned) {
	who, model := cs[at].who(), cs[at].model
	keep := []int{at}
	for i, c := range cs {
		if i != at && c.sameVendor(who, model) {
			keep = append(keep, i)
		}
	}
	out := make([]candidate, 0, len(keep))
	order := make([]Weighed, 0, len(keep))
	for _, i := range keep {
		out = append(out, cs[i])
		if i < len(pl.order) {
			w := pl.order[i]
			w.Turn = false
			order = append(order, w)
		}
	}
	pl.order = order
	pl.held = slices.DeleteFunc(slices.Clone(pl.held), func(c candidate) bool { return !c.sameVendor(who, model) })
	return out, pl
}

// notAmong is what of cs isn't in kept, in cs's order: the candidates
// strictOnly left out.
func notAmong(cs, kept []candidate) []candidate {
	var out []candidate
	for _, c := range cs {
		if !slices.ContainsFunc(kept, func(k candidate) bool {
			return k.who() == c.who() && k.model == c.model && k.effort == c.effort
		}) {
			out = append(out, c)
		}
	}
	return out
}

// stickKey is the conversation a stick is kept for: scope's, by the
// conversation's id, and a Claude Code subagent's apart from its lead's.
// Claude Code sends its session's id with every request of the session,
// its subagents' too, which say only by x-claude-code-agent-id that they
// are one (subagentOf). Under the session's key, a subagent's answer took
// the lead's stick over: the lead's next turn was judged by the cache of
// the subagent's conversation, moved to another account as "no-cache" or
// "cold" or to wherever the subagent had gone, and the lead's whole
// conversation written to that account's cache again (slkassinthehood on
// X: two Pro accounts' 5 hours spent in ten minutes). The lead's key is
// the session's as before, so what is kept of it, and Codex's leadFirst,
// which reads a lead's stick by its thread id, are as they were.
func stickKey(scope string, in http.Header, body []byte) string {
	return stickKeyOf(scope, in, affinityID(in, body))
}

// stickKeyOf is stickKey of a conversation whose affinityID is id.
func stickKeyOf(scope string, in http.Header, id string) string {
	key := scope + "|" + id
	if sub := subOf(in); sub != "" {
		key += "|agent:" + sub
	}
	return key
}
