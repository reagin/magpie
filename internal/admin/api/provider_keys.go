package api

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/provider"
)

// keyRoutes serve a provider's API keys: adding, replacing, resting and
// removing them.
func keyRoutes(mux *http.ServeMux) {
	// A provider's several keys: add one, put one in use, name or remove it.
	mux.HandleFunc("POST /api/keys/{action}", func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			ID, Key, Name, Ref string
			Refs               []string
			Protocol           provider.Protocol
			Weight             int
			Plan               string
			// a key's own account's balance query (action balance):
			// a blank token keeps the saved one, Clear drops both
			Token, User string
			Clear       bool
			// a key's own account's access key (action accesskey): a
			// blank Secret keeps the saved one for the same ID
			AccessKeyID, Secret string
			// Hours is how long a key turned off stays off, 0 for until
			// it is turned on again (infiniter on Discord), as login/off
			Hours float64
		}
		var added, had, removed int
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		var err error
		var moved []struct{}
		// the keys it had, so a key added is asked for its own models
		// (PrefillNewKeys)
		var held map[string]map[string]bool
		if a := r.PathValue("action"); a == "add" || a == "import" {
			held = provider.KeysHeld(in.ID)
		}
		switch r.PathValue("action") {
		case "add":
			err = provider.AddKey(in.ID, in.Name, in.Key, in.Protocol)
		case "import":
			// many keys pasted at once, one a line or comma separated
			added, had, err = provider.AddKeys(in.ID, provider.SplitKeys(in.Key), in.Protocol)
		case "protocol":
			err = provider.SetKeyProtocol(in.ID, in.Ref, in.Protocol)
		case "weight":
			err = provider.SetKeyWeight(in.ID, in.Ref, in.Weight)
		case "plan":
			// the plan a key is for (KeyAccount.Plan): its endpoints and
			// its models are that plan's
			err = provider.SetKeyPlan(in.ID, in.Ref, in.Plan)
		case "use":
			err = provider.UseKey(in.ID, in.Ref)
		case "remove":
			// the last key gone, or off, takes the provider's models away
			moved, err = reseat(func() error { return provider.RemoveKey(in.ID, in.Ref) })
		case "remove-many":
			// the keys picked in a long list, or every dead one, at once
			moved, err = reseat(func() (err error) { removed, err = provider.RemoveKeys(in.ID, in.Refs); return err })
		case "rename":
			err = provider.RenameKey(in.ID, in.Ref, in.Name)
		case "replace":
			err = replaceKey(in.ID, in.Ref, in.Key)
		case "balance":
			// the access token and user id of the account the key is
			// of, where it isn't the provider's (key_balance_auth.go)
			err = provider.SetKeyBalanceAuth(in.ID, in.Ref, in.Token, in.User, in.Clear)
		case "accesskey":
			// the AccessKey ID and Secret of the account the key is of,
			// which its plan is read with where the provider's is another
			// account's (key_access_key.go)
			err = provider.SetKeyAccessKey(in.ID, in.Ref, in.AccessKeyID, in.Secret, in.Clear)
		case "on", "off":
			moved, err = reseat(func() error {
				if r.PathValue("action") == "off" && in.Hours > 0 {
					return provider.SetKeyOffFor(in.ID, in.Ref, time.Now().Add(time.Duration(in.Hours*float64(time.Hour))))
				}
				return provider.SetKeyOn(in.ID, in.Ref, r.PathValue("action") == "on")
			})
		default:
			http.NotFound(rw, r)
			return
		}
		if err != nil {
			fail(rw, err)
			return
		}
		// a key that now takes requests has its models asked for: which
		// models a key sees is known only from its own list, and an off
		// key's isn't asked (#76), so until then a relay that hands out a
		// key per group would send the key nothing, or everything
		if a := r.PathValue("action"); a == "add" || a == "import" || a == "on" || a == "plan" {
			if p, err := provider.Find(in.ID); err == nil && p.Ready() && !p.Off && (len(p.KeysOn()) > 1 || a == "plan") {
				ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
				// and a key added is given the models its own list has
				// beside it, in the same wait (Young on Discord)
				var wg sync.WaitGroup
				if held != nil {
					wg.Go(func() { provider.PrefillNewKeys(ctx, held, in.ID) })
				}
				p.Fetch(ctx)
				wg.Wait()
				cancel()
			}
		}
		st := providersState()
		st.Moved, st.Added, st.Had, st.Removed = moved, added, had, removed
		writeJSON(rw, st)
	})
}

// replaceKey puts a new value in place of one of a provider's keys
// (#1869), keeping its name, place and settings (provider.ReplaceKey).
// A gateway key held to the key is held to it still (access.ReplaceAccount),
// and the key's rests are lifted, as its new value is yet to be refused:
// the ones it had by its old fingerprint, and the provider's own while it
// was the one key on (provider.RestKey).
func replaceKey(id, ref, key string) error {
	p, err := provider.Find(id)
	if err != nil {
		return err
	}
	var rest []string
	for _, k := range p.KeyList() {
		if k.ID == ref {
			rest = append(rest, p.ID+"#"+ref)
			if r := p.RestKey(k); k.On && r != rest[0] {
				rest = append(rest, r)
			}
		}
	}
	was, now, err := provider.ReplaceKey(id, ref, key)
	if err != nil {
		return err
	}
	if _, err := access.ReplaceAccount(p.ID, was, now); err != nil {
		return err
	}
	liftRests(rest)
	return nil
}

// liftRests lifts every rest of each key named, in the gateway this magpie
// serves, or else in the magpie on this computer that serves it. Swapped in
// tests.
var liftRests = func(keys []string) {
	gw := served.Load()
	for _, k := range keys {
		if gw != nil {
			gw.UnrestAll(k)
		} else if _, err := ownerUnrest(context.Background(), k, true); err != nil {
			log.Printf("key replaced: its rests kept: %v", err)
		}
	}
}
