package gateway

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/platform/lazyre"
)

// forbidden is a plain 403, or a plain 5xx (plainUnavailable), one
// request was given, and the rest it took: what forbiddenAlike and
// unforbid read.
type forbidden struct {
	c     candidate
	rest  Rest
	try   int    // its index in the route's Tries, -1 untraced
	words string // a 5xx's status and words (refusalWords); "" for a 403
}

// plainForbidden says a reply is a 403 that says nothing of why: no
// quota, credit, rate, verification, restriction, a model not served, nor
// the vendor too busy (vendorOverloaded), whose 403 every account meets.
// Such a 403 may be the key's or the request's.
func plainForbidden(c candidate, status int, body []byte) bool {
	return status == http.StatusForbidden && failureOf(c, status, body) == failOther &&
		!vendorOverloaded(status, body) && !modelRefused(status, body) && !codeAssistModelMissing(c.p, status, body)
}

// plainUnavailable says a reply is a 500, 502 or 503 that says nothing
// the account is at fault for, nor that the vendor is busy: no quota,
// credit, rate, overload (vendorOverloaded), no proxy down, not ChatGPT's
// reset (codex.Reset) or its protection refusal, each read on its own
// path. Such a 5xx may be an outage or the request's: an upstream, or a
// plugin putting its upstream's error in its own words, refusing a
// request it will always refuse (mycf_711 on Discord: 127 of one
// provider's 128 503s, "AIError AI服务异常" word for word, were one
// agent's request with an empty tool schema, and each walked every
// account into backoff). forbiddenAlike tells them apart: the same words
// from two accounts, while the provider answers other requests. A request
// that got no reply at all (unansweredWords) isn't one: its words are Go's
// about the connection, the same from every account whatever went wrong.
func plainUnavailable(c candidate, status int, body []byte) bool {
	switch carriedStatus(status, body) {
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable:
	default:
		return false
	}
	return failureOf(c, status, body) == failOther && !vendorOverloaded(status, body) &&
		!modelRefused(status, body) && !codex.Reset(status, body) && !protectionRefused(status, body) &&
		!fastjson.BodyHas(body, didNotStream) && !unansweredWords.Match(body) && refusalWords(status, body) != ""
}

// unansweredWords are the error Go's client gives a request that had no reply
// at all, as magpie writes it in a 502 (`<provider>: Post "<url>": EOF`):
// the connection closed or reset before a byte of a reply, or wasn't
// made. Two accounts' read word for word alike, the URL being the
// provider's, but say nothing of the request: two ChatGPT accounts'
// "Codex: Post …/backend-api/codex/responses: EOF" were taken for a 5xx
// the request gets (sameRefusal), and a Cindy subagent's turn was told
// the 502 after 1.7s, its last account not asked again after a moment
// as for any other 502 that passes (Zanghaihuase6m on X). The quote may
// come escaped, in the JSON of the error.
var unansweredWords = lazyre.New(`\b(?:Post|Get|Put|Patch|Delete|Head) \\?"[a-z][a-z0-9+.-]*://[^"\s]*\\?": `)

// idRun is a run in an error's words that differs from one try to the
// next: a request or trace id, a timestamp.
var idRun = lazyre.New(`[0-9a-fA-F][0-9a-fA-F-]{11,}|\d{6,}`)

// refusalWords is a 5xx's status and the words it said, ids left out
// (idRun), for two tries' to be compared; "" when it said nothing, as a
// bare 502 from a proxy down does, which proves nothing alike.
func refusalWords(status int, body []byte) string {
	w := strings.Join(strings.Fields(string(wordsOf(body))), " ")
	if w == "" {
		return ""
	}
	w = idRun.ReplaceAllString(w, "#")
	if len(w) > 512 {
		w = w[:512]
	}
	return strconv.Itoa(carriedStatus(status, body)) + " " + w
}

// answeringLately is how recently a provider must have answered a request
// for the same 5xx from two of its accounts to read as the request's: a
// provider answering others is up. One that answered nothing in it may be
// down, and rests as before, so an outage is backed off once this has
// passed since its last answer.
const answeringLately = 5 * time.Minute

// answeredLately says one of provider id's candidates answered a request
// within answeringLately.
func answeredLately(id string) bool {
	routed.Lock()
	at := routed.answered[id]
	routed.Unlock()
	return !at.IsZero() && time.Since(at) < answeringLately
}

// forbiddenAlike is the plain 403s of c's mates earlier in the request:
// another key or account of its provider, asked the same model at the
// same reasoning. Two of them refusing one request alike, it is the
// request that is refused, not each account (plugins#243,
// zygs1083-dotcom: Factory's 403 for a Claude Code wrapper it refused
// rested every account in turn, and the next requests found them all in
// backoff). A plain 5xx (words, refusalWords) is alike only to one of
// the same status and words; a 403 (words "") only to a 403.
// The rest of seen is returned beside them, for the request to keep.
func forbiddenAlike(seen []forbidden, c candidate, words string) (alike, others []forbidden) {
	for _, f := range seen {
		if f.c.p.ID == c.p.ID && f.c.model == c.model && f.c.effort == c.effort && f.c.who() != c.who() && f.words == words {
			alike = append(alike, f)
		} else {
			others = append(others, f)
		}
	}
	return alike, others
}

// unforbid takes back the rest a plain 403 took and the failures it
// counted, when a mate's alike 403 said the request was what was refused.
// A rest taken since, which isn't this one, stays.
func unforbid(f forbidden) {
	if f.rest.By == "off" || f.rest.Key == "" {
		return // it neither rested nor counted
	}
	routed.Lock()
	for _, k := range []string{f.c.restKey(), f.c.restID()} {
		if n := routed.failures[k]; n > 1 {
			routed.failures[k] = n - 1
		} else {
			delete(routed.failures, k)
		}
		if f.c.model == "" {
			break // restID is restKey: counted once
		}
	}
	routed.Unlock()
	restingUntil.Lock()
	if until, ok := restingUntil.m[f.rest.Key]; ok && until.Equal(f.rest.Until) {
		delete(restingUntil.m, f.rest.Key)
		delete(restingUntil.note, f.rest.Key)
	}
	restingUntil.Unlock()
}

// clearRest wakes a candidate that just answered, whether it was tried after
// a provider rest or after a model-specific rest.
func clearRest(key string) {
	restingUntil.Lock()
	kept := keptRest(restingUntil.note[key])
	delete(restingUntil.m, key)
	delete(restingUntil.note, key)
	delete(restingUntil.askedResting, key) // back, it is handed requests again
	restingUntil.Unlock()
	if kept {
		saveRests() // its rung starts over after a restart too
	}
	clearNotice(key) // it answered: its limit is over
}
