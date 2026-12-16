package gateway

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/bridge/codexsummary"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/replyread"
	"github.com/yetone/magpie/internal/provider"
)

// codexCompact compacts a conversation held by a magpie model: the model
// summarises it, and the summary goes back to Codex as the compaction item
// the backend would have made, marked as magpie's so magpie reads it back
// in later requests.
//
// A provider that answers the summary 404 — a relay that serves the
// conversation turn by turn but not the summary of it, "Upstream request
// failed" (#866) — or 405 or 501 (codex.LacksEndpoint), or 400 for an item of it it doesn't have (#1008),
// or a kind of item it doesn't take (codex.InputKindRefused: Command Code's
// "unsupported_input_item", #5181, #5259) is
// asked once more with the conversation as plain text, none of its items'
// ids or sealed reasoning in it; when that fails too the summary is
// magpie's own, the conversation's user messages and last reply,
// so the compaction still completes and Codex goes on. So is one the
// ChatGPT backend answers 502 "response protection is unavailable" (vs on
// Discord): the same long history failed so on every account and model,
// and as plain text was summarised — and one it breaks off with that
// refusal after the reply began, HTTP 200 and an error event (#1270). Any
// other failure (401, 429, 500) goes back to Codex with its status, said
// as the compaction's, with who answered it (codex.CompactFailed).
//
// The summary is asked for whole (codex.AskWhole): a reply that breaks off, or
// ends incomplete, is a failure the next account or member answers, as
// one that fails before it begins, and is never taken for the summary.
// When none is left and the last one's stream broke off, the summary is
// magpie's own (#3526): Codex, told a 502, asked the same huge summary
// over until the guard held it, and the conversation could neither compact
// nor go on. One that ended incomplete is still told so. One conversation's
// compaction that keeps failing stops being asked for a while
// (codex.CompactFails, #2274).
func (s *Server) codexCompact(w http.ResponseWriter, r *http.Request, body []byte) {
	key, model := codex.CompactKey(body), modelOf(body)
	// Codex's compaction on the model a thread is leaving: one that fails
	// is compacted locally, as Codex would have the turn's own model do
	// it (codex.PreviousModelCompaction), never the turn's failure. On CodexPath
	// too (canlee886 on X): Codex's own "OpenAI" provider asks the turn's
	// model again only on some paths, and when that fails too it shows
	// the old model's refusal. A ChatGPT account held at the cap the user
	// set in magpie failed every turn of a thread switched to Grok, then
	// to Azure, with "You've hit your usage limit", as the old model
	// stays Codex's previous one until a compaction gets through
	prev := codex.PreviousModelCompaction(r, body)
	if msg, held := s.compactFails.Held(key, model); held && !prev {
		log.Printf("codex compaction: %s", msg)
		writeError(w, provider.Responses, http.StatusBadRequest, msg)
		return
	}
	if turn, ok := codex.LocalCompactionTurn(r.Header.Get(codex.TurnMetadataHeader)); ok {
		r = r.Clone(r.Context())
		r.Header.Set(codex.TurnMetadataHeader, turn)
	}
	// the summary has codex.CompactWithin, Codex hearing nothing meanwhile: past
	// it, the summary is magpie's own, which Codex still takes (#5275)
	client := r.Context()
	budget, stop := context.WithCancelCause(client)
	timer := time.AfterFunc(codex.CompactWithin, func() { stop(sideTimedOut{"compaction summary", codex.CompactWithin}) })
	defer func() {
		timer.Stop()
		stop(context.Canceled)
	}()
	late := func() bool { _, ok := sideTimeout(budget); return ok }
	lateSummary := func() string {
		why := fmt.Sprintf("no summary came in %s, and Codex stops waiting at 5 minutes", codex.CompactWithin)
		log.Printf("codex compaction: %s: %s; compacting locally", model, why)
		return localSummary(body, why)
	}
	r = r.WithContext(budget)
	r = codex.AskWhole(r)
	r = codex.AskCompaction(r)
	ask := func(r *http.Request, b []byte) (*codex.Recorder, codex.CompactResult, error) {
		rec := codex.NewRecorder()
		s.serve(rec, r, provider.Responses, b)
		if rec.Status >= 400 {
			return rec, codex.CompactResult{}, nil
		}
		res, err := codex.CompactReply(rec.Body.Bytes())
		if t := bytes.TrimSpace(rec.Body.Bytes()); err == nil && res.Status == "" && (len(t) == 0 || t[0] != '{') {
			// a stream with no response.completed stopped before its end:
			// what it had said is no summary (#2274)
			err = errEndedShort
		}
		return rec, res, err
	}
	rec, res, err := ask(r, body)
	// A relay of the ChatGPT backend takes developer alone: the summary
	// ask went to it with the developer messages as system ones
	// (forVendor, #2955), and it refused every one, 400 "System messages
	// are not allowed", three of the failures holding the conversation
	// (codex.CompactFails, #5067) — while the turns around it, developer as
	// they came, are taken. Asked again with the roles as the client
	// sent them, the swap off, the summary is taken the way the turns
	// are; when that is refused too, the ask goes on as text, as for the
	// shapes below. An older sub2api says only "Upstream request failed"
	// for the same refusal, and one may say it in an error event after a
	// 200 (roleRefused); a summary with no developer message to give back
	// is not asked again the same
	if roleRefused(rec, err) && !late() && !bytes.Equal(codex.DeveloperItemsAsSystem(body), body) {
		who, msg := compactFailure(body, rec)
		if err != nil {
			msg = "broken off: " + err.Error()
		}
		log.Printf("codex compaction: %s answered %d (%s); asking again with the roles as the client sent them", who, rec.Status, msg)
		rec, res, err = ask(codex.AskAsSent(r), body)
	}
	local := ""
	if late() {
		local = lateSummary()
		rec, res, err = codex.NewRecorder(), codex.CompactResult{}, nil
	} else if first := rec.Status; codex.LacksEndpoint(first) || codex.ItemNotFound(rec) || codex.InputKindRefused(rec, err) || roleRefused(rec, err) || protectionRefused(first, rec.Body.Bytes()) ||
		summaryTooLarge(rec) || err != nil && protectionWords.MatchString(err.Error()) {
		who, msg := compactFailure(body, rec)
		if err != nil {
			msg = "broken off: " + err.Error()
		}
		log.Printf("codex compaction: %s answered %d (%s); asking again with the conversation as text", who, first, msg)
		rec, res, err = ask(r, codex.PlainCompact(body))
		if late() {
			local = lateSummary()
			rec, res, err = codex.NewRecorder(), codex.CompactResult{}, nil
		} else if rec.Status >= 400 || err != nil {
			again := ""
			if err != nil {
				again = "broken off: " + err.Error()
			} else {
				_, again = compactFailure(body, rec)
			}
			log.Printf("codex compaction: %s answered %d again (%s); compacting locally", who, rec.Status, again)
			local = localSummary(body, fmt.Sprintf("%s answered %d to the summary request: %s", who, first, msg))
			rec, res, err = codex.NewRecorder(), codex.CompactResult{}, nil
		}
	}
	if prev && local == "" && (rec.Status >= 400 || err != nil) {
		// the thread's old model can't summarise it — Codex's sign-in used
		// up, the model gone — and the turn is on another: compacted
		// locally, the thread goes on on the model it was switched to,
		// where the refusal failed every turn of it (hiwise_aigc on X)
		who, msg := compactFailure(body, rec)
		if err != nil {
			msg = "broken off: " + err.Error()
		}
		log.Printf("codex compaction: %s answered %d (%s) on the model the thread is leaving; compacting locally", who, rec.Status, msg)
		local = localSummary(body, fmt.Sprintf("%s answered %d to the summary request: %s", who, rec.Status, msg))
		rec, res, err = codex.NewRecorder(), codex.CompactResult{}, nil
	}
	if local == "" && (err != nil && strings.HasSuffix(err.Error(), errEndedShort.Error()) || summaryEndedShort(rec)) {
		// nobody left, and the last one's stream broke off before its end
		// (#2274): the words before the cut are no summary, and Codex,
		// told a 502, asked the same huge summary over, three times, until
		// the guard held it and the conversation could neither compact nor
		// go on (#3526). A translated reply that stopped short comes as a
		// 502 saying so (summaryEndedShort), the same cut. The summary is
		// magpie's own, as when no model can be asked at all; the summary
		// as text isn't tried, the cut was in what the model wrote, not in
		// what it was asked
		who, _ := compactFailure(body, rec)
		why := provider.APIError(rec.Body.Bytes(), "")
		if err != nil {
			why = err.Error()
		}
		log.Printf("codex compaction: %s: %s; compacting locally", who, why)
		local = localSummary(body, why)
		rec, res, err = codex.NewRecorder(), codex.CompactResult{}, nil
	}
	if rec.Status >= 400 {
		// said as the compaction's failure, with who answered it: a bare
		// "Fake: 502 Bad Gateway" read as Codex's own, and a body with
		// nothing in it as "Unknown error" (outrageous_piglet on Discord);
		// the vendor's code, param and Retry-After go with it
		who, msg := compactFailure(body, rec)
		s.compactFails.Failed(key, rec.Status, msg)
		for k, vs := range rec.Header() {
			if k != "Content-Length" && k != "Content-Type" {
				w.Header()[k] = vs
			}
		}
		writeVendorError(w, provider.Responses, rec.Status, codex.CompactFailed(who, rec.Status, msg), rec.Body.Bytes())
		return
	}
	if err == nil && local == "" && res.Status == "incomplete" {
		// cut short — its output limit — it's no summary (#2274)
		why := "unknown"
		var d struct {
			Reason string `json:"reason"`
		}
		if json.Unmarshal(res.IncompleteDetails, &d) == nil && d.Reason != "" {
			why = d.Reason
		}
		err = fmt.Errorf("%s (%s)", replyread.IncompleteReply, why)
	}
	if err != nil && prev {
		who, _ := compactFailure(body, rec)
		log.Printf("codex compaction: %s: %v on the model the thread is leaving; compacting locally", who, err)
		local, err = localSummary(body, who+": "+err.Error()), nil
	}
	if err != nil {
		who, _ := compactFailure(body, rec)
		msg := "compaction: " + who + ": " + err.Error() + ", so there is no summary"
		s.compactFails.Failed(key, http.StatusBadGateway, err.Error())
		writeError(w, provider.Responses, 502, msg)
		return
	}
	if local == "" && strings.TrimSpace(res.Summary()) == "" && codex.CalledTool(res.Output) {
		// a model deep in a conversation of tool calls goes on calling
		// them, offered none or not: DeepSeek through a group answered the
		// summary request with reasoning and an exec_command call, 3 times
		// in a row (Lucy on Discord, auto-deepseek-v4-1-flash). Whatever
		// let it — an upstream that reads calls out of its text with no
		// tools offered, a history tool declared as a stub that it calls
		// anyway — the history's calls are what it follows. Asked again
		// with the conversation as text, there's no exchange of calls to
		// go on with; when it still writes no summary, magpie compacts
		// without a model, so Codex goes on rather than failing over and
		// over
		who, _ := compactFailure(body, rec)
		called := codex.AnsweredWith(res.Output)
		log.Printf("codex compaction: %s wrote no summary%s; asking again with the conversation as text", who, called)
		prec, pres, perr := ask(r, codex.PlainCompact(body))
		switch {
		case late():
			local = lateSummary()
		case perr == nil && prec.Status < 400 && pres.Status != "incomplete" && strings.TrimSpace(pres.Summary()) != "":
			rec, res = prec, pres
		default:
			again := "no summary" + codex.AnsweredWith(pres.Output)
			if perr != nil {
				again = perr.Error()
			} else if prec.Status >= 400 {
				_, msg := compactFailure(body, prec)
				again = fmt.Sprintf("%d: %s", prec.Status, msg)
			}
			log.Printf("codex compaction: %s asked again as text: %s; compacting locally", who, again)
			local = localSummary(body, who+" wrote no summary"+called+", asked again as text: "+again)
		}
	}
	var sum strings.Builder
	if local != "" {
		sum.WriteString(local)
	} else {
		sum.WriteString(res.Summary())
	}
	if strings.TrimSpace(sum.String()) == "" && prev {
		sum.WriteString(localSummary(body, "the model wrote no summary"+codex.AnsweredWith(res.Output)))
	}
	if strings.TrimSpace(sum.String()) == "" {
		why := "the model wrote no summary" + codex.AnsweredWith(res.Output)
		s.compactFails.Failed(key, http.StatusBadGateway, why)
		writeError(w, provider.Responses, 502, "compaction: "+why)
		return
	}
	if client.Err() != nil {
		// Codex left before it was answered: what was made never reaches
		// it, so the conversation is no shorter and is no success; Codex
		// asks the same huge summary again (#5275)
		why := "Codex left before the summary reached it"
		if local != "" {
			why += " (magpie's own)"
		}
		log.Printf("codex compaction: %s: %s", model, why)
		s.compactFails.Failed(key, 499, why)
		return
	}
	s.compactFails.Done(key)
	id := res.ID
	if id == "" {
		id = fmt.Sprintf("resp_magpie_%d", time.Now().UnixNano())
	}
	item := map[string]any{"type": "compaction", "id": "cmp_" + strings.TrimPrefix(id, "resp_"),
		"encrypted_content": codexsummary.Encrypted(sum.String())}
	done := map[string]any{"id": id, "object": "response", "status": "completed", "output": []any{item}}
	if len(res.Usage) > 0 {
		done["usage"] = res.Usage
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	w.WriteHeader(200)
	for _, ev := range []map[string]any{
		{"type": "response.created", "response": map[string]any{"id": id, "object": "response", "status": "in_progress", "output": []any{}}},
		{"type": "response.output_item.added", "output_index": 0, "item": item},
		{"type": "response.output_item.done", "output_index": 0, "item": item},
		{"type": "response.completed", "response": done},
	} {
		b, _ := json.Marshal(ev)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev["type"], b)
	}
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

// summaryEndedShort is a summary ask answered 502 because the reply
// stopped before its end: a translated one serve held whole and found
// cut (errEndedShort, #3526, Edward4226's third shape). The words end
// the vendor's line of the error, before what upstreamTold names it by.
func summaryEndedShort(rec *codex.Recorder) bool {
	if rec.Status != http.StatusBadGateway {
		return false
	}
	line, _, _ := strings.Cut(provider.APIError(rec.Body.Bytes(), ""), replyread.MagpieSays)
	line = strings.TrimSuffix(line, " (HTTP 502)")
	return strings.HasSuffix(line, errEndedShort.Error())
}

// upstreamFailed is a relay's own word that the provider behind it turned
// the request away, without saying why: "flyapi: Upstream request failed"
// came as a 404 (#866), "apex: Upstream request failed" as a 400
// invalid_request_error (#1511), Open Design's "[code=upstream_error]
// Provider returned error" as a 400 (vendorUnsaidWords). Codex asking the
// same relay itself compacts, so the summary request is asked again as
// text, and compacted without a model when that fails too.
func upstreamFailed(rec *codex.Recorder) bool {
	return rec.Status >= 400 && rec.Status < 500 && rec.Status != http.StatusUnauthorized &&
		rec.Status != http.StatusForbidden && rec.Status != http.StatusTooManyRequests &&
		(codex.UpstreamFailedWords.Match(rec.Body.Bytes()) || vendorUnsaidWords.Match(rec.Body.Bytes()))
}

// roleRefused is a summary ask a relay turned away in words that may be
// the role the swap gave it: a relay of the ChatGPT backend takes
// developer alone, and the summary went to it with the developer messages
// as system ones (forVendor, #2955), refused "System messages are not
// allowed" (#5067) as a current sub2api passes it on, or "Upstream request
// failed" as an older one words every refusal (upstreamFailed) — as a 4xx,
// or as an error event in the summary's 200 stream, which had counted
// toward the guard without either retry. The summary is asked again the
// way the turns go (codex.AskAsSent), and as text when that is refused too.
func roleRefused(rec *codex.Recorder, err error) bool {
	if rec.Status >= 400 {
		return upstreamFailed(rec) || rec.Status == http.StatusBadRequest && codex.SystemRefusedWords.Match(rec.Body.Bytes())
	}
	return err != nil && (codex.SystemRefusedWords.MatchString(err.Error()) || codex.UpstreamFailedWords.MatchString(err.Error()) || vendorUnsaidWords.MatchString(err.Error()))
}

// summaryTooLarge is a summary request refused for its size: past the
// vendor's byte cap (413; DeepSeek's "Failed to buffer the request body:
// length limit exceeded", celestial_eagle_99230 on Discord) or past the
// model's window. Codex's remote compaction asks nothing smaller after
// either (it trims only by its token estimate against the catalog's
// window, and a 1M window holds more bytes than the cap takes), so told
// of it, Codex could neither compact nor go on. The summary is asked
// again as text, its images left out and long outputs cut
// (codex.PlainCompact), and compacted without a model when that is refused
// too.
func summaryTooLarge(rec *codex.Recorder) bool {
	return rec.Status == http.StatusRequestEntityTooLarge || overflowed(rec.Status, rec.Body.Bytes())
}

// compactFailure names who answered a summary request with a failure — the
// provider, the model and the provider's base URL — and what it said.
func compactFailure(body []byte, rec *codex.Recorder) (who, msg string) {
	model := modelOf(body)
	who = cmp.Or(rec.Header().Get(providerHeader), strings.SplitN(model, "/", 2)[0]) +
		" (" + cmp.Or(rec.Header().Get(modelHeader), model)
	if p, _, ok := provider.Resolve(model); ok {
		if u := cmp.Or(p.Base(provider.Responses), p.Base(provider.Chat), p.Base(provider.Anthropic)); u != "" {
			who += ", " + u
		}
	}
	return who + ")", provider.APIError(rec.Body.Bytes(), http.StatusText(rec.Status))
}

// localSummary is a summary made without a model: what the user asked (the
// summaries before this one with it), the latest of it kept, and the last
// reply.
func localSummary(body []byte, why string) string {
	_, items := codex.CompactItems(body)
	var asked []string
	last := ""
	for _, it := range items {
		role, text := codex.ItemText(it)
		if role == "user" {
			text = itemUserWords(it, text)
		}
		text = strings.TrimSpace(text)
		switch {
		case text == "" || text == codex.CompactPrompt:
		case role == "user":
			asked = append(asked, text)
		case role == "assistant":
			last = text
		}
	}
	from, n := len(asked), 0
	for from > 0 && n+len(asked[from-1]) <= codex.LocalSummaryMax {
		from--
		n += len(asked[from])
	}
	var b strings.Builder
	b.WriteString("magpie compacted this conversation without a model (" + why + "), so this is no summary: it is what the user asked")
	if from > 0 {
		fmt.Fprintf(&b, " (the latest %d of %d messages)", len(asked)-from, len(asked))
	}
	b.WriteString(" and the last reply. Look at the workspace for where the work stands before going on.\n\n## The user's messages\n")
	for _, a := range asked[from:] {
		b.WriteString("\n" + a + "\n")
	}
	if last != "" {
		b.WriteString("\n## The last reply\n\n" + last + "\n")
	}
	return b.String()
}

// itemUserWords is what the user said in a user message, part by part
// (userWords): the context Codex puts in as the user (AGENTS.md, the
// environment, a turn aborted) is left out, as Codex's own local
// compaction leaves it out (collect_user_messages) and puts it back after
// the compaction; a summary holding it carries it twice, and a large
// AGENTS.md takes the room of what the user asked (plugins#1414). A
// summary before this one is kept. A subagent's task, an agent_message,
// is kept as it is.
func itemUserWords(it map[string]any, text string) string {
	if s, _ := it["type"].(string); s != "message" && s != "" {
		return text
	}
	ps, ok := it["content"].([]any)
	if !ok {
		return userWords(text)
	}
	var said []string
	for _, p := range ps {
		m, _ := p.(map[string]any)
		if t, _ := m["text"].(string); t != "" {
			if w := userWords(t); w != "" {
				said = append(said, w)
			}
		}
	}
	return strings.Join(said, "\n")
}
