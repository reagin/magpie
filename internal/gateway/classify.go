package gateway

// A rule with an intent (provider.Rule.Intent) is for a kind of message:
// as a user's turn begins, the group's classifier model is asked which of
// the intents the user's message is — once, before the turn goes anywhere,
// and never again within it. The call goes through magpie itself, so the
// classifier is any model magpie has, with its keys, failover and usage;
// it shows in the usage as magpie's own call. When it can't say
// (it fails, is slow, or answers something else) no intent matches, and
// the trace tells why.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/classify"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// userText is what the user said to begin the turn: the words (userSaid)
// of the last user message that has any — not what agents add to it, or
// put in after it, for the model (<system-reminder>…, a task
// notification, an agent list) — its middle left out when long.
func userText(req *Request) string {
	_, text := lastSaid(req, len(req.Messages))
	const head, tail = 3000, 1000
	return classify.CutMiddle(text, head, tail)
}

// lastSaid is the last user message before index end that has words of
// the user's (userSaid): its index and those words, or -1 and "".
func lastSaid(req *Request, end int) (int, string) {
	for i := min(end, len(req.Messages)) - 1; i >= 0; i-- {
		if m := req.Messages[i]; m.Role == "user" {
			if text := userSaid(m); text != "" {
				return i, text
			}
		}
	}
	return -1, ""
}

// turnBefore is what was said in the conversation before the user's
// message the classifier is asked about (userText's): the user's message
// before it (userSaid, its middle left out past classify.PriorCap, as the
// message's is) and the assistant's last reply between the two — its
// text alone, its end kept past classify.PriorCap, where an answer sums up or
// asks. A tool call's arguments, a tool's result, thinking, a search's
// hits and the system prompt are never in either; a reply of only tool
// calls is none.
func turnBefore(req *Request) (user, reply string) {
	at, _ := lastSaid(req, len(req.Messages))
	if at < 0 {
		return "", ""
	}
	from, user := lastSaid(req, at)
	for i := at - 1; i > from && reply == ""; i-- {
		if m := req.Messages[i]; m.Role == "assistant" {
			reply = classify.AssistantSaid(m)
		}
	}
	if r := []rune(reply); len(r) > classify.PriorCap {
		reply = "…" + string(r[len(r)-classify.PriorCap:])
	}
	return classify.CutMiddle(user, classify.PriorCap*3/4, classify.PriorCap/4), reply
}

// openingTask is the conversation's first user message (userSaid), its
// middle left out past classify.OpeningCap, when it is neither the
// message the classifier is asked about nor the one before it
// (turnBefore's user): deep in a long session the two latest messages
// (继续, now the tests) say little of what the work is, and Switchyard's
// judge is told the task the session began with for it.
func openingTask(req *Request) string {
	at, _ := lastSaid(req, len(req.Messages))
	if at < 0 {
		return ""
	}
	from, _ := lastSaid(req, at)
	for i := 0; i < from; i++ {
		if m := req.Messages[i]; m.Role == "user" {
			if text := userSaid(m); text != "" {
				return classify.CutMiddle(text, classify.OpeningCap*3/4, classify.OpeningCap/4)
			}
		}
	}
	return ""
}

// saidImages is how many images the user's message the classifier is asked
// about comes with (userText's, lastSaid): its own, not those of a tool's
// result or of a message before it.
func saidImages(req *Request) int {
	at, _ := lastSaid(req, len(req.Messages))
	if at < 0 {
		return 0
	}
	n := 0
	for _, p := range req.Messages[at].Parts {
		if p.Kind == ir.Image {
			n++
		}
	}
	return n
}

// askLeast asks model the classifier's question, body at the effort
// classify.AskEffort gives it. An upstream that turns the effort away — a
// relay that knows no reasoning_effort, one that takes none of the
// levels — is asked again without it, as before, and from then on: the
// classifier answers wherever it did. spare: another classifier is asked
// should it fail (askChat).
func (s *Server) askLeast(wait time.Duration, spare bool, held access.Identity, model string, body func(effort string) []byte) (string, error) {
	effort := classify.AskEffort(model)
	p, m, ok := provider.Resolve(model)
	if effort != "" && ok && !s.fits(p.ID, classify.EffortField(m), provider.Chat) {
		effort = ""
	}
	a, err := s.askChat(wait, spare, held, model, body(effort))
	var f chatFailed
	if effort == "" || !errors.As(err, &f) {
		return a, err
	}
	if refused, _ := ownEffortRefused(f.code, f.body, effort); !refused {
		return a, err
	}
	s.markUnfit(p.ID, classify.EffortField(m), provider.Chat)
	return s.askChat(wait, spare, held, model, body(""))
}

// askWaited is the classifier a request's routing groups ask, each
// question a wait ctx's watch knows of (noteWait): a routing group's
// decision model is asked before the request's route is begun. Each
// classifier asked, the next of a group's list or a nested group's, is
// given the whole wait Settings names (classifyTimeout), as its label
// says: a first of two given two thirds of it was stopped at 10 of its 15
// seconds (Yi_timeL on X). Together they are given no more than
// classifyAllTimeout, from the first one asked: each level given the
// whole wait with no bound held a request through three ruled groups
// three waits before routing it, past the unrouted watch's 2 minutes
// (heatonz on Discord, v0.1.2215). One asked with less than its wait left
// gets what is left, and isn't rested if it doesn't answer in it
// (cutShort); one asked once it is spent goes by its group's order at
// once, as for a classifier that didn't answer.
func (s *Server) askWaited(ctx context.Context) classifier {
	var mu sync.Mutex
	var until time.Time
	// the caller's accounts (a gateway key's, the group the request names)
	// hold its classifier's calls too, as they hold magpie's other calls
	// for it (accountHolds): only the accounts, not the key's models, as
	// the classifier is the group's pick, not the caller's. They are
	// magpie's own requests: with those set to some accounts (OwnAgent),
	// those hold them in place of the agent's
	caller := access.Caller(ctx)
	own := provider.AgentAccounts(OwnAgent)
	if len(own) > 0 {
		caller = beforeAgent(ctx)
	}
	return func(held access.Identity, model string, intents []string, prev classify.Before, effort bool, text string) (classify.Verdict, error) {
		mu.Lock()
		now := time.Now()
		if until.IsZero() {
			until = now.Add(classifyAllTimeout())
		}
		left := until.Sub(now)
		mu.Unlock()
		if left <= 0 {
			return classify.Verdict{}, waitSpent{fmt.Errorf("%s not asked: the %s the request's classifiers are given together was spent by the routing group above or a classifier before it", model, classifyAllTimeout())}
		}
		defer noteWait(ctx, "decision model")()
		who := access.Identity{Accounts: caller.Accounts, Group: caller.Group}
		if len(own) > 0 {
			who = who.HeldToAgent(OwnAgent, own)
		}
		who = who.HeldToGroup(held.Group, held.Accounts)
		return s.askClassifierIn(min(classifyTimeout(), left), who, model, intents, prev, effort, text)
	}
}

// askClassifier asks a decision provider's model through its own API, and
// any other model through the gateway itself, as a client would: which of
// intents the message is and, when effort, how hard the turn is, each in a
// call of its own, at once.
func (s *Server) askClassifier(model string, intents []string, prev classify.Before, effort bool, text string) (classify.Verdict, error) {
	return s.askClassifierIn(classifyTimeout(), access.Identity{}, model, intents, prev, effort, text)
}

// askClassifierIn is askClassifier given wait to answer in, all of the
// classifier's wait or what a request has left of it (askWaited), held
// to who's accounts, when it names any.
func (s *Server) askClassifierIn(wait time.Duration, who access.Identity, model string, intents []string, prev classify.Before, effort bool, text string) (classify.Verdict, error) {
	if p, m, ok := provider.Resolve(model); ok && p.DecidesModel(m) {
		return s.askDecider(wait, who, p, m, intents, prev, effort, text)
	}
	// an OpenAI key's gpt-6-luna: asked at OpenAI's Decisions API, as Jev
	// is at System One (zyh6036 on X), not through chat
	if p, m, ok := provider.Resolve(model); ok {
		if d, ok := p.OpenAIDecider(m); ok && !decisionsRefusedNow(d) {
			t0 := time.Now()
			v, err := s.askDecider(wait, who, p, m, intents, prev, effort, text)
			var refused decideRefused
			if !errors.As(err, &refused) || !decisionsUnserved(d, refused.status, refused.body) {
				return v, err
			}
			// Decisions doesn't serve the key (a project without it, a
			// request it reads otherwise): gpt-6-luna is asked through
			// chat, as before, in what is left of the wait, and for an
			// hour (zyh6036 on X: no turn was told, each went to the
			// group's first member)
			noteDecisionsRefused(d)
			log.Printf("routing: OpenAI's Decisions API didn't serve %s (%v): asked through chat for %s", model, err, decisionsOffFor)
			if wait -= time.Since(t0); wait <= 0 {
				return classify.Verdict{}, err
			}
		}
	}
	// a group of decision models: each in turn (decide_group.go)
	if v, ok, err := s.askDecisionGroup(wait, who, model, intents, prev, effort, text); ok {
		return v, err
	}
	if prev.Thumb != "" && !s.classifierSees(model) {
		// the group shows its classifier the image, and this one takes
		// none: told how many there are, as with the group's own off
		prev.Thumb = ""
	}
	var v classify.Verdict
	var ierr, eerr error
	var wg sync.WaitGroup
	if len(intents) > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var a string
			if a, ierr = s.askLeast(wait, prev.Then > 0, who, model, func(effort string) []byte { return classify.Body(model, effort, intents, prev, text) }); ierr == nil {
				v.Intent, v.Said, ierr = classify.ReadIntent(a, intents)
			}
		}()
	}
	if effort {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var a string
			if a, eerr = s.askLeast(wait, prev.Then > 0, who, model, func(effort string) []byte { return classify.EffortBody(model, effort, prev, text) }); eerr == nil {
				v.Effort, v.Score, eerr = classify.ReadEffort(a)
			}
		}()
	}
	wg.Wait()
	if ierr != nil {
		return classify.Verdict{}, ierr
	}
	if eerr != nil && len(intents) > 0 {
		v.Effort, v.Score = "", 0
		return v, classify.EffortFailed{Err: eerr}
	}
	if eerr != nil {
		return classify.Verdict{}, eerr // the effort alone was asked
	}
	return v, nil
}

// askChat sends a chat model body through the gateway and returns its
// answer's text, if it comes in wait.
// held, when it names accounts, holds it to them, as heldByGroup does a
// request through a group.
//
// A call the wait ends is magpie's own limit running out, as an image's
// description's is (sideTimedOut, #2318): the usage log said "the agent
// canceled the request", a 499 no failure, though no agent had
// (ESern29751 on X).
//
// spare: another of the group's classifiers is asked should this one
// fail, so its accounts' rests aren't waited out (sparedPatience): a
// vendor's 502 or a dropped connection is still tried again in place, as
// every last route is (passing), and then it is the next one's turn
// (qinzhidaoa on X: one classifier answering 502 lost every turn's
// intent).
func (s *Server) askChat(wait time.Duration, spare bool, held access.Identity, model string, body []byte) (string, error) {
	ctx, cancel := context.WithTimeoutCause(context.Background(), wait, sideTimedOut{"decision model", wait})
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://magpie/v1/chat/completions", nil)
	if err != nil {
		return "", err
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("User-Agent", RouterAgent)
	// its temperature 0 is magpie's, left out where the model refuses it
	// (openAIReasoningSampling)
	r = r.WithContext(OwnSampling(r.Context()))
	if len(held.Accounts) > 0 {
		r = r.WithContext(access.WithIdentity(r.Context(), held))
	}
	if spare {
		r = r.WithContext(context.WithValue(r.Context(), sparedPatience{}, true))
	}
	w := httptest.NewRecorder()
	s.serve(w, r, provider.Chat, body)
	if ctx.Err() != nil {
		if wait < classifyTimeout() {
			return "", cutShort(model, wait)
		}
		return "", fmt.Errorf("%s gave no answer in %s", model, wait)
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		return "", fmt.Errorf("%s: %d, not an answer", model, w.Code)
	}
	if w.Code >= 300 || out.Error != nil {
		msg := http.StatusText(w.Code)
		if out.Error != nil && out.Error.Message != "" {
			msg = out.Error.Message
		}
		return "", chatFailed{fmt.Errorf("%s: %s", model, msg), w.Code, w.Body.Bytes()}
	}
	if len(out.Choices) == 0 {
		return "", classify.AnswerError{Err: fmt.Errorf("%s gave no answer", model)}
	}
	return out.Choices[0].Message.Content, nil
}

// RouterAgent is the User-Agent magpie's own classifier calls carry.
const RouterAgent = "magpie-router/1"

var (
	classifyKeep = 10 * time.Minute // an answer, for the same message and intents
	classifyRest = 30 * time.Second // after a failure, before the classifier is asked again
)

// classifyTimeout is how long the classifier is given to answer, its
// provider's failover included. It is Settings' Classifier timeout (#2934:
// a Kiro subscription's haiku needed more than the 8 seconds it was fixed
// at), read as each turn asks, in classifyUnit seconds. Each classifier a
// request asks, the next of a group's list or a nested group's, is given
// it whole, as the setting says, within classifyAllTimeout (askWaited).
func classifyTimeout() time.Duration {
	return settings.Shared().ClassifyWait() / time.Second * classifyUnit
}

// classifyAllTimeout is the most a request's classifiers are given
// together, from the first one asked: the most Settings' timeout goes to
// (ClassifyTimeoutMost), so classifiers that don't answer never hold a
// turn past the unrouted watch's 2 minutes (heatonz on Discord), however
// many groups or listed classifiers it goes through.
func classifyAllTimeout() time.Duration {
	return settings.ClassifyTimeoutMost * classifyUnit
}

// classifyUnit is a second of classifyTimeout: a test makes it shorter,
// rather than wait the seconds out.
var classifyUnit = time.Second

// classifier asks a model which of intents text is — the intent, or ""
// for none of them — and, when effort, how much reasoning the turn wants. prev is what
// the conversation's turn before was said to be: a message that only
// carries on from it is the same. held is the accounts the group asking
// holds the call to (classifierHeld): its question is the group's spend,
// so it goes on the group's accounts as the turn does (AWilsonPeng on X).
type classifier func(held access.Identity, model string, intents []string, prev classify.Before, effort bool, text string) (classify.Verdict, error)

var classified = struct {
	sync.Mutex
	m      map[string]classifiedAs
	failed map[string]classifyFailure // classifier model → its last failure
	// last: classifier model → why it couldn't say when last asked, an
	// answer that wasn't one among them; gone once it answers
	// (ClassifierFailure, #1929)
	last map[string]classifyFailure
	// group: routing group id → why its classifier couldn't say when that
	// group last asked it; gone once it answers that group
	// (GroupClassifierFailure)
	group    map[string]groupFailure
	inflight map[string]*classifyCall
}{
	m:        map[string]classifiedAs{},
	failed:   map[string]classifyFailure{},
	last:     map[string]classifyFailure{},
	group:    map[string]groupFailure{},
	inflight: map[string]*classifyCall{},
}

type groupFailure struct {
	classifyFailure
	model string
}

type classifyCall struct {
	done chan struct{}
	v    classify.Verdict
	err  error
}

type classifiedAs struct {
	v  classify.Verdict
	at time.Time
}

type classifyFailure struct {
	err string
	at  time.Time
}

// waitSpent is a classifier not asked, or cut off before its own wait
// was out, because the classifiers asked before it in the request spent
// what the request's classifiers are given together (askWaited,
// classifyAllTimeout): nothing says it is down, so it isn't left to rest
// for it.
type waitSpent struct{ error }

// cutShort is the waitSpent of a classifier given wait, less than its own
// because that was what the request had left of classifyAllTimeout, that
// didn't answer in it.
func cutShort(model string, wait time.Duration) error {
	return waitSpent{fmt.Errorf("%s gave no answer in the %s left of the request's classifier wait, the %s its classifiers are given together, spent by the routing group above or a classifier before it",
		model, wait.Round(time.Millisecond), classifyAllTimeout())}
}

// classifyTurn is ask's answer for the message, from what was asked before
// when it can be: the same message and intents within classifyKeep. A
// classifier that failed is left to rest for classifyRest rather than
// making every turn wait out its timeout. Concurrent calls asking the
// same question share the answer in flight.
//
// An answer is the same on whichever account it was asked, so held
// doesn't part the answers kept; a failure is the accounts' it was asked
// on, so one account's limit rests the classifier for the groups held to
// it alone.
func classifyTurn(ask classifier, held access.Identity, model string, intents []string, prev classify.Before, effort bool, text string) (v classify.Verdict, cached bool, err error) {
	rest := model
	if len(held.Accounts) > 0 {
		rest += "\x00" + strings.Join(held.Accounts, "\x00")
	}
	h := sha256.New()
	h.Write([]byte(model + "\x00" + strings.ToLower(strings.Join(intents, "\x00")) + "\x00" + prev.Intent + "\x00" + prev.Effort + "\x00" + prev.Task + "\x00" + prev.User + "\x00" + prev.Reply + "\x00" + prev.Tools + "\x00" + strconv.Itoa(prev.Images) + "\x00" + prev.Thumb + "\x00" + prev.Prompt + "\x00" + strconv.FormatBool(effort) + "\x00" + text))
	key := hex.EncodeToString(h.Sum(nil))
	now := time.Now()
	classified.Lock()
	if c, ok := classified.m[key]; ok && now.Sub(c.at) < classifyKeep {
		classified.Unlock()
		return c.v, true, nil
	}
	if c, ok := classified.inflight[key]; ok {
		classified.Unlock()
		<-c.done
		return c.v, c.err == nil, c.err
	}
	if f, ok := classified.failed[rest]; ok && now.Sub(f.at) < classifyRest {
		classified.Unlock()
		return classify.Verdict{}, false, fmt.Errorf("%s failed %s ago (%s); not asked again for now", model, now.Sub(f.at).Round(time.Second), f.err)
	}
	c := &classifyCall{done: make(chan struct{}), err: errors.New("classifier did not finish")}
	classified.inflight[key] = c
	classified.Unlock()
	// Release waiters even if ask panics; its caller still sees the panic.
	defer func() {
		classified.Lock()
		delete(classified.inflight, key)
		close(c.done)
		classified.Unlock()
	}()
	v, err = ask(held, model, intents, prev, effort, text)
	classified.Lock()
	defer classified.Unlock()
	c.err = err
	if errors.As(err, new(classify.EffortFailed)) {
		// the intent alone, said this time and not kept: the effort is
		// asked again with the next turn
		c.v, c.err = v, nil
		if was, ok := classified.last[model]; !ok || was.err != err.Error() {
			log.Printf("routing: the classifier %s couldn't say: %s", model, err)
		}
		classified.last[model] = classifyFailure{err: err.Error(), at: time.Now()}
		delete(classified.failed, rest)
		return v, false, err
	}
	if errors.As(err, new(classify.IntentFailed)) {
		// the effort alone, said this time and not kept, nor rested for
		c.v = v
		if was, ok := classified.last[model]; !ok || was.err != err.Error() {
			log.Printf("routing: the classifier %s couldn't say: %s", model, err)
		}
		classified.last[model] = classifyFailure{err: err.Error(), at: time.Now()}
		delete(classified.failed, rest)
		return v, false, err
	}
	if err != nil {
		f := classifyFailure{err: err.Error(), at: time.Now()}
		if !errors.As(err, new(classify.AnswerError)) && !errors.As(err, new(waitSpent)) {
			classified.failed[rest] = f
		}
		if was, ok := classified.last[model]; !ok || was.err != f.err {
			// said once in the log, not at every turn it fails the same way
			log.Printf("routing: the classifier %s couldn't say: %s", model, f.err)
		}
		classified.last[model] = f
		return classify.Verdict{}, false, err
	}
	c.v = v
	delete(classified.failed, rest)
	delete(classified.last, model)
	classified.m[key] = classifiedAs{v: v, at: time.Now()}
	if len(classified.m) > 4096 {
		for k, c := range classified.m {
			if time.Since(c.at) > classifyKeep {
				delete(classified.m, k)
			}
		}
	}
	return v, false, nil
}

// classifiedFor notes what group's classifiers, list, gave the group's
// turn: err, the last one's when none could say, or an answer. A failure
// is the one each classifier last had (classified.last), resting from it
// or not, so the group's card says the vendor's words and when they were
// said, not the rest's; with several, each one's, in order.
func classifiedFor(group string, list []string, err error) {
	classified.Lock()
	defer classified.Unlock()
	if err == nil || len(list) == 0 {
		delete(classified.group, group)
		return
	}
	f := classifyFailure{err: err.Error(), at: time.Now()}
	if len(list) == 1 {
		if last, ok := classified.last[list[0]]; ok {
			f = last
		}
	} else {
		var whys []string
		for i, m := range list {
			why := f.err
			if last, ok := classified.last[m]; ok {
				why = last.err
				if i == 0 || last.at.Before(f.at) {
					f.at = last.at
				}
			}
			whys = append(whys, m+": "+why)
		}
		f.err = strings.Join(whys, "; ")
	}
	classified.group[group] = groupFailure{classifyFailure: f, model: ClassifiersKey(list)}
}

// ClassifiersKey is the key of a group's classifiers, list in order,
// that GroupClassifierFailure reads a failure by: a classifier's own id
// when it is the one (as it has always been), so a changed list reads
// as the group's classifier changed.
func ClassifiersKey(list []string) string { return strings.Join(list, ",") }

// GroupClassifierFailure is why group's classifier, model (or its
// classifiers' ClassifiersKey), couldn't say
// which intent or effort a turn of that group's was, the last time the
// group asked it, and when; ok is false once it answers the group, before
// the group asks it, and after the group's classifier changed. The Routing
// page says it on that group's card alone: keyed by the classifier, a
// group no request reached showed the failures of another group that
// shares its classifier, as though its own turns were being judged (jjt on
// Discord: "claude难易", not in use, said Claude Haiku's weekly limit).
func GroupClassifierFailure(group, model string) (why string, at time.Time, ok bool) {
	classified.Lock()
	defer classified.Unlock()
	f, ok := classified.group[group]
	if !ok || f.model != model {
		return "", time.Time{}, false
	}
	return f.err, f.at, true
}

// ClassifierFailure is why model, a routing group's classifier, couldn't
// say which intent or effort a turn is the last time it was asked, and
// when; ok is false once it answers, and before it is asked. The Routing
// page says it on the group's card (#1929, versun): a classifier that fails
// at every turn otherwise only showed in each request's own details, while
// its group's rules with an intent quietly never matched.
func ClassifierFailure(model string) (why string, at time.Time, ok bool) {
	classified.Lock()
	defer classified.Unlock()
	f, ok := classified.last[model]
	return f.err, f.at, ok
}

// sparedPatience marks a classifier's call with another classifier after
// it: serve waits out none of its accounts' rests (askChat).
type sparedPatience struct{}

// patienceSpared reports whether r is such a call.
func patienceSpared(r *http.Request) bool {
	spared, _ := r.Context().Value(sparedPatience{}).(bool)
	return spared
}

// chatFailed is a classifier's answer that was an error, with its status
// and body, for askLeast to read.
type chatFailed struct {
	error
	code int
	body []byte
}
