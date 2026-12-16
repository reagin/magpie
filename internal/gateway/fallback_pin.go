package gateway

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yetone/magpie/internal/provider"
)

// pinTo is cands narrowed to the account a request names in AccountHeader
// (its user, or its id in the routing trace), and pl with them. Nothing
// else is tried in its place: a caller that names one account asks about
// that one. The error says why none is left: no such account, one that
// doesn't list the model, or one resting. A name that isn't ASCII comes
// percent-encoded (pinnedName), and matches as written or decoded.
//
// One the user turned off is found too, when no account routing plans is
// named (pinOff): it is sent the request alone, as Test on account…
// sends one a test (tmr11235 on X: a plugin testing an account before it
// is turned on). offOK is false for a caller held to limits (keyHolds,
// accountHolds), which is told no rather than reaching it.
//
// sc is what the caller may be told and use (pinScopeOf): an account it
// may not be told of is said as the request named it, and left out of the
// list of those there are; one it may not use is answered as no such
// account, so naming one finds out nothing of it. nil is everything.
func pinTo(raw string, cands []candidate, pl planned, from provider.Protocol, offOK bool, sc *pinScope) ([]candidate, planned, int, string) {
	want := pinnedName(raw)
	told, uses := sc.told, sc.uses
	name := func(w Weighed) string {
		if told(w) {
			return w.shown()
		}
		return strconv.Quote(want)
	}
	// notFound is the answer for no such account, naming those the caller
	// may be told of: also the one for an account it may not be told of,
	// so a held key learns nothing of one by naming it
	notFound := func() string {
		// each as the header takes it, with the name the user gave it beside
		var have, said []string
		for _, w := range append(slices.Clone(pl.order), pl.left...) {
			if (w.Kind == "account" || w.Kind == "key") && w.Who != "" && told(w) && !slices.Contains(have, w.Who) {
				have = append(have, w.Who)
				s := w.Who
				if n := w.shown(); n != w.Who {
					s += " (" + n + ")"
				}
				said = append(said, s)
			}
		}
		msg := fmt.Sprintf("%s: no account %q serves this model", AccountHeader, want)
		if len(said) > 0 {
			msg += "; its accounts are " + strings.Join(said, ", ")
		}
		return msg
	}
	// by its stable id too, as AccountsPath lists it: "<provider>/<id>",
	// or the id alone; a key so, whatever it is named
	targets := pinTargets(want, append(slices.Clone(pl.order), pl.left...))
	match := func(w Weighed, c *candidate) bool {
		return strings.EqualFold(want, w.Who) || want == w.ID || strings.EqualFold(raw, w.Who) || raw == w.ID || pinnedBy(targets, w, c)
	}
	var out []candidate
	var order []Weighed
	var rests []string
	for i, c := range cands {
		if i >= len(pl.order) || !match(pl.order[i], &c) {
			continue
		}
		r, ok := restOf(c.restKey())
		if !ok && c.restID() != c.restKey() {
			r, ok = restOf(c.restID())
		}
		if ok {
			if told(pl.order[i]) {
				rests = append(rests, fmt.Sprintf("%s rests until %s (%s)", c.label(), r.Until.Format(time.RFC3339), r.Why))
			} else {
				rests = append(rests, fmt.Sprintf("%q rests until %s", want, r.Until.Format(time.RFC3339)))
			}
			continue
		}
		out, order = append(out, c), append(order, pl.order[i])
	}
	if len(out) > 0 {
		return out, planned{order: order}, 0, ""
	}
	if len(rests) > 0 {
		return nil, pl, http.StatusTooManyRequests, AccountHeader + ": " + strings.Join(rests, "; ") + "; no other account is tried in its place"
	}
	// an account or key the user's own list in magpie leaves the model
	// out of (provider.AccountServes) is told so, and where to change it:
	// the plan's wording sent a user to the vendor's plan for a list
	// magpie kept (#8603)
	localList := func(w Weighed) string {
		return fmt.Sprintf("%s: %s's own list of models in magpie leaves out %s. Add it in Providers → the account's Models, or with magpie provider account-models %s", AccountHeader, name(w), w.Model, w.Provider)
	}
	for _, w := range pl.left {
		if !match(w, nil) {
			continue
		}
		switch {
		case !uses(w):
			return nil, pl, http.StatusNotFound, notFound()
		case w.Held:
			return nil, pl, http.StatusForbidden, fmt.Sprintf("%s: the gateway key may not use %s's account", AccountHeader, name(w))
		case w.Capped > 0 && told(w):
			msg, _ := cappedError(w.Model, []Weighed{w}, time.Now())
			return nil, pl, http.StatusTooManyRequests, AccountHeader + ": " + msg + "; no other account is tried in its place"
		case w.Capped > 0:
			return nil, pl, http.StatusTooManyRequests, fmt.Sprintf("%s: %s is past the cap magpie sets on it; no other account is tried in its place", AccountHeader, name(w))
		case w.Barred:
			return nil, pl, http.StatusBadRequest, localList(w)
		default:
			return nil, pl, http.StatusBadRequest, fmt.Sprintf("%s: %s's plan doesn't list %s", AccountHeader, name(w), w.Model)
		}
	}
	if c, w, found := pinOff(raw, want, targets, cands, pl, from); found {
		switch {
		case !uses(w):
			return nil, pl, http.StatusNotFound, notFound()
		case !offOK:
			return nil, pl, http.StatusForbidden, fmt.Sprintf("%s: %s is turned off in magpie, and a gateway key held to limits doesn't send to an account that is off", AccountHeader, name(w))
		case w.Unlisted:
			return nil, pl, http.StatusBadRequest, localList(w)
		}
		w.Unlisted = false
		return []candidate{c}, planned{order: []Weighed{w}}, 0, ""
	}
	return nil, pl, http.StatusNotFound, notFound()
}

// pinnedName is the account AccountHeader names, raw as the request sent
// it. A header value is ASCII on the wire, and fetch refuses to send one
// that isn't, so a user named in other letters (北冥, plugins#615) is sent
// percent-encoded (encodeURIComponent): it is read back decoded. A value
// that isn't a valid encoding of UTF-8 is the name as written.
func pinnedName(raw string) string {
	if !strings.Contains(raw, "%") {
		return raw
	}
	if d, err := url.PathUnescape(raw); err == nil && utf8.ValidString(d) {
		return strings.TrimSpace(d)
	}
	return raw
}

// unservedTry says c's try failed as the vendor refusing the model as one
// it doesn't serve the account or key (modelRefused, codeAssistModelMissing):
// what restAfterMarked rests for that model alone.
func unservedTry(c candidate, status int, body []byte) bool {
	return failure(status, body) == failOther && (modelRefused(status, body) || codeAssistModelMissing(c.p, status, body))
}

// unlistedNext takes out of a plan's unlisted accounts (planned.unlisted,
// their rows in ws) those of key, "<provider>/<model>", not resting for the
// model: the next ones asked once the accounts whose own list has the model
// refused it as one they don't serve. The rest are returned too, for
// none to be asked twice.
func unlistedNext(cs []candidate, ws []Weighed, key string) (next []candidate, nextW []Weighed, restCs []candidate, restWs []Weighed) {
	for i, c := range cs {
		_, resting := restingOf(c)
		if c.p.ID+"/"+c.model != key || resting {
			restCs = append(restCs, c)
			if i < len(ws) {
				restWs = append(restWs, ws[i])
			}
			continue
		}
		next = append(next, c)
		if i < len(ws) {
			w := ws[i]
			w.Unlisted = false // asked, after those that list the model
			nextW = append(nextW, w)
		}
	}
	return next, nextW, restCs, restWs
}

// askUnlisted moves the rows of the unlisted accounts asked next (ws) from
// a route's left to its order, after the row of c, the one that refused
// the model: the Routing page has them asked, not "unlisted, skipped".
func askUnlisted(order, left []Weighed, c candidate, ws []Weighed) ([]Weighed, []Weighed) {
	asked := make(map[string]bool, len(ws))
	for _, w := range ws {
		asked[w.ID+"/"+w.Model] = true
	}
	left = slices.DeleteFunc(slices.Clone(left), func(w Weighed) bool { return w.Unlisted && asked[w.ID+"/"+w.Model] })
	at := slices.IndexFunc(order, func(w Weighed) bool { return w.ID == c.rest && w.Model == c.model })
	if at < 0 {
		return append(slices.Clip(order), ws...), left
	}
	return slices.Concat(order[:at+1], ws, order[at+1:]), left
}
