// Package gwmw is the gateway's middleware point: what changes a request
// on its way through the gateway and its reply on the way back. It has two places,
// each with its own failure policy:
//
//   - Agent: a request an agent sent, in the agent's own API, before the
//     gateway routes it, and its reply as the agent gets it. The JS gateway
//     middleware (internal/plugin/middleware) is the one there, registered as
//     the server starts. It fails open: a middleware that fails leaves the
//     request as it was. A Run that is also Tried changes the body again
//     for each provider the gateway tries the request on, and one that is
//     also Accounts can have an account passed over for the request.
//   - Masker: what magpie sends to a vendor, masked as the settings say,
//     and what the vendor answers with the values back (internal/privacy/masking,
//     registered as the server starts). It fails closed: when the settings ask for masking and
//     no masker is served, or the masker fails, nothing is sent.
package gwmw

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
)

// Info is what an agent middleware is told of a request.
type Info struct {
	Protocol string `json:"protocol"` // the agent's API: anthropic, chat, responses, gemini
	Model    string `json:"model"`
	Stream   bool   `json:"stream"`
	Path     string `json:"path"`
	Agent    string `json:"agent,omitempty"`
	// Caller is the agent the request came from, here or on the first of
	// the magpies that passed it on: what a plugin's chat.headers is told
	// as input.caller. nil when no agent is known.
	Caller *Caller `json:"caller,omitempty"`
}

// Caller is the agent a request came from, as the gateway records it:
// its id, the name people know it by, and the computers it came through
// when other magpies passed it on (the agent's first; empty for an agent
// on this computer). The same shape and value as a plugin's
// chat.headers input.caller, so a plugin reads one caller wherever it is
// told one.
type Caller struct {
	Agent string   `json:"agent"`
	Name  string   `json:"name"`
	Via   []string `json:"via"`
}

// Reject is a request a middleware turned away: the agent gets Status with
// Message in its API's error shape.
type Reject struct {
	Status  int
	Message string
}

// Agent is a middleware on agents' requests.
type Agent interface {
	// Begin is asked as a request starts; nil leaves it alone
	Begin(Info) Run
}

// Run is an agent middleware on one request.
type Run interface {
	// Request is the body the gateway, or the next middleware, gets; a
	// Reject ends the request there
	Request(body []byte) ([]byte, *Reject)
	// Wrap is the writer the reply goes through; done writes what it holds
	Wrap(w http.ResponseWriter) (http.ResponseWriter, func())
	// End is the request's end, after done
	End()
}

// To is the provider a request is tried on, as a middleware is told it.
type To struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Account string `json:"account,omitempty"` // the subscription's kind (claude, antigravity, …); empty for a key
	Model   string `json:"model"`             // the model asked of it, by its id there
	// Origin is the scheme://host[:port] the provider is sent to, with no
	// userinfo, path, query or fragment (provider.UpstreamOrigin); empty for a
	// plugin, or a provider whose protocols go to different hosts.
	Origin string `json:"origin,omitempty"`
}

// Tried is a Run that also changes the body each provider the request is
// tried on is sent: Tried is that try's body, in the agent's API, and
// changes no other try's.
type Tried interface {
	Tried(body []byte, to To) []byte
}

// Account is the subscription account a request is about to be tried on,
// as the gateway knows it. Agent, User and Plan are who it is
// (provider.Account) and never reach a middleware: a middleware is told a
// ref made from them (internal/plugin/middleware's accountRef). A zero Agent is
// a try on a key, no account.
type Account struct {
	Agent, User, Plan string
	ID, Name, Model   string // the provider, and the model asked of it there
}

// Accounts is a Run asked, before each try, whether the account it goes
// to may be used for this request: skip says it may not, and the gateway
// goes on to the next as it does past an account that can't be used,
// resting nothing. by names the middleware that said so.
type Accounts interface {
	Account(a Account) (skip bool, by string)
}

// Masker masks what magpie sends to a vendor and puts the values back in
// what comes back. It reads its settings itself; Wanted is the core's
// reading of whether any are asked for.
type Masker interface {
	// JSON is body masked, and how many values it swapped
	JSON(body []byte) ([]byte, int)
	// Text is s masked, and how many values it swapped
	Text(s string) (string, int)
	// Restore is s with the values masked before back
	Restore(s string, escaped bool) string
	// Writer wraps w so what is written has the values back; done writes
	// what it still holds
	Writer(w http.ResponseWriter) (http.ResponseWriter, func())
}

// Hit is one value a masker found, told without the value: its kind,
// the finder that found it (rule, yours, word, model or known), its
// placeholder, what was done with it (Action: "" masked, "warn" sent as
// written, "block" masked and the request to be held back), and as much
// of it as may be kept where it may not (Head, its first character or a
// key's prefix, and Len, how many it has).
type Hit struct {
	Kind, By, Placeholder, Action, Head string
	Len                                 int
}

// Blocks says hits have a value the user asked to hold a request back
// for.
func Blocks(hits []Hit) bool {
	for _, h := range hits {
		if h.Action == "block" {
			return true
		}
	}
	return false
}

// Teller is a Masker that says what it masked too, for the record of
// what was masked; one that doesn't is counted only.
type Teller interface {
	// JSONHits is JSON, with each value it swapped, once for each place
	JSONHits(body []byte) ([]byte, []Hit)
	// TextHits is Text, with each value it swapped
	TextHits(s string) (string, []Hit)
	// Value is the value behind a placeholder, while the masker remembers
	// it
	Value(placeholder string) (string, bool)
}

// ContextTeller is a Teller whose masking can wait (for a local model's
// turn) and stops waiting when ctx ends: the client went away, or the
// gateway gave up on the request. It then fails, as a masker that can't
// mask does, and nothing is sent.
type ContextTeller interface {
	JSONHitsContext(ctx context.Context, body []byte) ([]byte, []Hit)
	TextHitsContext(ctx context.Context, s string) (string, []Hit)
}

var (
	mu      sync.Mutex
	agents  []*Agent
	maskers []*Masker
)

func add[T any](l *[]*T, v T) (remove func()) {
	e := &v
	mu.Lock()
	*l = append(*l, e)
	mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			mu.Lock()
			defer mu.Unlock()
			*l = slices.DeleteFunc(slices.Clone(*l), func(x *T) bool { return x == e })
		})
	}
}

// Use registers an agent middleware until remove; those registered run in
// that order on the request, and the reply goes back through them the
// other way.
func Use(a Agent) (remove func()) { return add(&agents, a) }

// Agents are the agent middlewares registered now, in their order.
func Agents() []Agent {
	mu.Lock()
	defer mu.Unlock()
	out := make([]Agent, len(agents))
	for i, a := range agents {
		out[i] = *a
	}
	return out
}

// Mask serves m until remove. Registering one while another is served
// stacks: the last serves until it is removed.
func Mask(m Masker) (remove func()) { return add(&maskers, m) }

// ErrUnmasked is the error a request gets when masking is wanted and
// nothing can mask it.
var ErrUnmasked = errors.New("masking is on, but no masker serves it, so nothing was sent")

// Served is the masker that serves now: the last one registered.
func Served() (Masker, bool) {
	mu.Lock()
	defer mu.Unlock()
	if n := len(maskers); n > 0 {
		return *maskers[n-1], true
	}
	return nil, false
}

// Masking is the masker for a request: nil, nil when masking isn't wanted;
// ErrUnmasked when it is and none serves. Fail closed.
func Masking(wanted bool) (Masker, error) {
	if !wanted {
		return nil, nil
	}
	if m, ok := Served(); ok {
		return m, nil
	}
	return nil, ErrUnmasked
}

// Safely runs a masker's call: one that panics is an error, not a request
// sent as it is.
func Safely[T any](f func() T) (out T, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("masking failed, so nothing was sent: %v", r)
		}
	}()
	return f(), nil
}
