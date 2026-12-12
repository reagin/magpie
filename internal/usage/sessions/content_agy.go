package sessions

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/agy"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// CallHasContent says whether ContentOf reads what was said in c.
func CallHasContent(c store.Call) bool { return slices.Contains(contentAgents, contentFormat(c)) }

// agyContent is what was said in an agy call, a model's step of its
// conversation's transcript: what came after the step of the call before
// it (the user's words, the tools' results), and the step's own thinking,
// words and tool calls. A step agy wrote again is read as it was written
// last, as the Sessions page reads it (agyTranscript).
func agyContent(c store.Call, add func(input bool, p store.Part) bool) error {
	step, err := strconv.Atoi(strings.TrimPrefix(c.Msg, "agy:"+c.Session+":"))
	if err != nil || c.Session == "" || !strings.HasPrefix(c.Msg, "agy:"+c.Session+":") {
		return errNoPlace
	}
	path := c.File
	if path == "" || agy.RowOnly(path) {
		if path = agyTranscriptOf(c.Session); path == "" {
			return errNoPlace
		}
	}
	order, steps, err := agy.StepsIn(path, nil)
	if err != nil {
		return err
	}
	at := slices.Index(order, step)
	if at < 0 {
		return errNoPlace
	}
	from := at
	for from > 0 && !agy.CallStep(steps[order[from-1]]) {
		from--
	}
	for _, i := range order[from:at] {
		for _, p := range agy.Parts(steps[i]) {
			if !add(true, p) {
				return nil
			}
		}
	}
	for _, p := range agy.Parts(steps[step]) {
		if p.Role == "assistant" {
			p.Model = c.Model
		}
		if !add(false, p) {
			return nil
		}
	}
	return nil
}

// agyTranscriptOf is the transcript of agy's conversation id, in any
// folder agy keeps them in (agyCallFiles) or in a WSL distro's; "" when
// there is none.
func agyTranscriptOf(id string) string {
	for _, f := range allowed(distinctOf(agyCallFiles(), wslCallFiles("agy"))) {
		if f.Key == "agy:"+id && !agy.RowOnly(f.Path) {
			return f.Path
		}
	}
	return ""
}

// FindAgyStep is the agy call a gateway request that ended at end, with
// tokens, was, when its transcripts have one and only one: agy sends no
// session header, so its gateway records name no conversation, and usage's
// matcher pairs them with a step by the same counts and times
// (agyStepLongest). Its input counts the prompt less the cache read and the
// cache write, as the gateway's do; one that counts the read in its input is
// matched with that taken out (usage's localMatchTokens).
func FindAgyStep(end time.Time, tokens store.Tokens) (store.Call, bool) {
	if tokens.Input+tokens.Output+tokens.CacheRead+tokens.CacheWrite == 0 {
		return store.Call{}, false
	}
	var found store.Call
	n := 0
	for _, c := range callsFor(end.Add(-agy.StepLongest-time.Minute), "", "agy") {
		if c.Agent != "agy" || end.Before(c.Time.Add(-2*time.Second)) || end.After(c.Time.Add(agy.StepLongest)) || !agy.TokensMatch(c.Tokens, tokens) {
			continue
		}
		if found, n = c, n+1; n > 1 {
			return store.Call{}, false
		}
	}
	return found, n == 1
}
