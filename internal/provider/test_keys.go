package provider

import (
	"context"
	"net/http"
	"sync"

	"github.com/yetone/magpie/internal/platform/probelog"
)

// KeyTest is one key's answers in TestEveryKey: the key by its id
// (KeyInfo.ID) and how it is shown (KeyShown), with a result for each
// model in the order they were asked.
type KeyTest struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Results []Result `json:"results"`
}

// everyKeyAtOnce is how many requests TestEveryKey has out at once in
// all, whatever the number of keys.
const everyKeyAtOnce = 8

// TestEveryKey is TestModels on each key that is on, each test pinned to
// its key (TestOn), so a dead key, or one its vendor serves some models on
// and not others, shows: TestModels asks each model with the first key
// that serves it. A key has at most four requests out at a time, as
// TestModels sends, and everyKeyAtOnce go out in all, so a provider of
// many keys doesn't flood its vendor. A key's first model is asked alone:
// refused (401), the key is dead, and its other models aren't asked, each
// given that answer. Nil for a signed-in provider, one with fewer than
// two keys on, or no models: TestModels is the test then.
func (p Provider) TestEveryKey(ctx context.Context, models []string) []KeyTest {
	if p.Account != nil || len(models) == 0 {
		return nil
	}
	on := p.KeysOn()
	if len(on) < 2 {
		return nil
	}
	ctx = withUnreached(p.ownRequests(p.Via(ctx), probelog.KindTest))
	all := make(chan struct{}, everyKeyAtOnce)
	ask := func(id, model string) Result {
		all <- struct{}{}
		defer func() { <-all }()
		if err := context.Cause(ctx); err != nil {
			// stopped, or out of time, before its turn came
			return Result{Model: model, Error: "not asked: " + err.Error()}
		}
		return p.testOne(TestOn(ctx, id), model)
	}
	out := make([]KeyTest, len(on))
	var wg sync.WaitGroup
	for i, k := range on {
		out[i] = KeyTest{ID: keyID(k.Key), Name: KeyShown(k.Name, k.Key), Results: make([]Result, len(models))}
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, rs := out[i].ID, out[i].Results
			if rs[0] = ask(id, models[0]); !rs[0].OK && rs[0].Status == http.StatusUnauthorized {
				for j := 1; j < len(rs); j++ {
					rs[j] = rs[0]
					rs[j].Model = models[j]
				}
				return
			}
			one := make(chan struct{}, 4)
			var kw sync.WaitGroup
			for j := 1; j < len(models); j++ {
				kw.Add(1)
				go func() {
					defer kw.Done()
					one <- struct{}{}
					defer func() { <-one }()
					rs[j] = ask(id, models[j])
				}()
			}
			kw.Wait()
		}()
	}
	wg.Wait()
	return out
}

// AccountsBarred and KeysBarred are why a test of a model went to no
// account, or key, when every one that's on has a list of models of its
// own that leaves it out (AccountServes): with where to change that, by
// the labels the account's row shows. The GUI translates them whole.
const (
	AccountsBarred = "every account that's on is set not to serve this model: in Providers, click the model count on an account's row (such as “2 models”), tick this model and Save, or choose All models"
	KeysBarred     = "every key that's on is set not to serve this model: in Providers, click the model count on a key's row (such as “2 models”), tick this model and Save, or choose All models"
)

// keysBarred says whether a key that's on sees model, by its plan and its
// vendor's list, and every such key's own list of models leaves it out.
func (p Provider) keysBarred(model string) bool {
	sees := false
	for _, k := range p.KeysOn() {
		if !p.Serves(k, model) {
			continue
		}
		if p.AccountServes(keyID(k.Key), model) {
			return false
		}
		sees = true
	}
	return sees
}

// keySeeing is p with the key a test of model on proto goes with: of
// the keys routing takes the model to (KeysFor: one the user lets serve
// it, whose plan and list have it), one made for that API, else one made
// for any. A provider without keys is left as it is.
func (p Provider) keySeeing(proto Protocol, model string) (Provider, bool) {
	if len(p.KeysOn()) == 0 {
		return p, true
	}
	keys, _, _, _ := p.KeysFor(model, nil)
	for _, want := range []Protocol{proto, ""} {
		for _, k := range keys {
			if k.Protocol == want {
				return p.WithKey(k.KeyAccount), true
			}
		}
	}
	return p, false
}

// testWith is the key or account an endpoint's test goes with, and the
// model it asks: the first key on made for proto, else for any, with a
// model of its to test there (one the user lets it serve, AccountModels),
// else the first such key with none; a provider without keys, with the
// model picked from every account's, as the account that serves it
// (routedTo). ok is false when no key is on for proto.
func (p Provider) testWith(proto Protocol) (Provider, string, bool) {
	keys := p.KeysOn()
	if len(keys) == 0 {
		model := p.testModel(p, proto)
		return p.routedTo(model), model, true
	}
	var first Provider
	found := false
	for _, want := range []Protocol{proto, ""} {
		for _, k := range keys {
			if k.Protocol != want {
				continue
			}
			q := p.WithKey(k)
			if model := p.testModel(q, proto); model != "" {
				return q, model, true
			}
			if !found {
				first, found = q, true
			}
		}
	}
	if found {
		return first, "", true
	}
	return p, "", false
}

// accountFor is p as the account of its accounts on a request for model
// goes to first (AccountsFor); ok is false when the user set every one
// not to serve it. A provider of keys is left as it is.
func (p Provider) accountFor(model string) (Provider, bool) {
	if p.Account == nil {
		return p, true
	}
	out, _, _ := p.AccountsFor(model, nil)
	if len(out) == 0 {
		return p, false
	}
	return out[0].Provider, true
}

// routedTo is q, the key or account an endpoint's test goes with, as the
// account a request for model goes to: the model is picked from every
// account's on, and asked of one that serves it (#4992). With no model,
// or none that may serve it, q is left as it is.
func (q Provider) routedTo(model string) Provider {
	if model == "" {
		return q
	}
	if a, ok := q.accountFor(model); ok {
		return a
	}
	return q
}

// loggedAs is ctx with its test's row in the request log named for q,
// the account the test asked, when that is another of p's than p (the
// row says who answered, as the gateway's rows do).
func (p Provider) loggedAs(ctx context.Context, q Provider) context.Context {
	if q.Account == nil || p.Account != nil && q.Account.User == p.Account.User {
		return ctx
	}
	return q.ownRequests(ctx, probelog.KindTest)
}

// keyFor is p using the first key on that works with proto: one made for
// it, else one made for any. A provider without keys is left as it is.
func (p Provider) keyFor(proto Protocol) (Provider, bool) {
	keys := p.KeysOn()
	if len(keys) == 0 {
		return p, true
	}
	for _, want := range []Protocol{proto, ""} {
		for _, k := range keys {
			if k.Protocol == want {
				return p.WithKey(k), true
			}
		}
	}
	return p, false
}
