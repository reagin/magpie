package provider

// PLUGIN-SERVED (see AGENTS.md): Devin ("devin") is a retired built-in
// subscription, served by its plugin alone,
// @magpie-community/opencode-devin-auth (provider.BuiltinRetired). Its
// sign-in, requests and usage are the plugin's; what is left here reads
// the accounts signed in to the built-in for the move onto the plugin
// (migrate_side.go), installs and runs the Devin CLI the plugin and the
// devin agent use, and shapes the models listed under "devin" (families,
// variants, contexts, images). A fix belongs in the plugin
// (github.com/magpie-community/plugins, packages/devin), with the mover's
// min raised in internal/provider/migrate_side.go.

// Here is who the devin CLI's account is and the models it offers.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/platform/edit"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/provider/devin"
	"github.com/yetone/magpie/internal/settings"
)

var devinStatus = &cliIdentity{name: "devin", exe: func() string { return devin.Executable() }, ask: askDevinStatus, mark: devinSignInMark}

// devinSignInMark is the key credentials.toml keeps, hashed, as the mark
// cliIdentity asks again on a change of; "" when it can't be read.
func devinSignInMark() string {
	b, err := readAccountFile(devin.CredentialsPath())
	if errors.Is(err, os.ErrNotExist) {
		return "none"
	}
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// devinIdentity is who Devin's CLI says is signed in; see cliIdentity.
func devinIdentity() (user, plan string, ok bool) {
	if settings.AccountDiscoveryOff() {
		return "", "", false
	}
	return devinStatus.get()
}

// askDevinStatus asks the CLI who is signed in. An ask that fails, runs out
// of time (it asks Devin's servers) or prints something else couldn't tell,
// and the account stays as it was (#154): only a CLI that says nobody is,
// whose account's token was refused, or that keeps no credentials.toml, is
// sure of nobody.
func askDevinStatus() (user, plan string, ok bool, err error) {
	return askDevinStatusAt(context.Background(), "")
}

// askDevinStatusAt asks the CLI who is signed in in home ("" for its own),
// through the proxy ctx names, else the account's (devinCommand).
func askDevinStatusAt(ctx context.Context, home string) (user, plan string, ok bool, err error) {
	if settings.AccountDiscoveryOff() {
		return "", "", false, nil
	}
	path := devin.Executable()
	if path == "" {
		return "", "", false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, devin.IdentityTimeout)
	defer cancel()
	out, err := devinCommand(ctx, home, path, "auth", "status").Output()
	user, plan, _ = devin.ParseStatus(string(out))
	switch {
	case user != "":
		return user, plan, true, nil
	case devin.SignedOut(string(out)), noDevinKey(home):
		return "", "", false, nil
	case err == nil:
		err = errors.New("devin auth status printed no account")
	}
	return "", "", false, err
}

// noDevinKey says the account signed in in home keeps no credentials: the
// CLI can only be sure of nobody, whatever it printed.
func noDevinKey(home string) bool {
	_, _, err := DevinAuthAt(home)
	return err != nil
}

// devinDeclared is what Devin's own list gives each model id: how long a prompt
// it takes and the most tokens its reply may hold. A family id takes the
// numbers of the variant it follows; a variant without numbers takes its
// family's, as devin.ModelsFlatten leaves them. Empty until the CLI list is read.
func devinDeclared() map[string][2]int {
	out := map[string][2]int{}
	for _, f := range devinCached() {
		window, most := f.Window(), f.Reply()
		if window > 0 || most > 0 {
			out[f.UID] = [2]int{window, most}
			for _, a := range f.Aliases {
				out[a] = [2]int{window, most}
			}
			for _, t := range f.Tiers() {
				if _, ok := out[f.UID+"-"+t]; !ok {
					out[f.UID+"-"+t] = [2]int{window, most}
				}
			}
		}
		for _, m := range f.Models {
			w, o := m.Context, m.Output
			if w == 0 {
				w = window
			}
			if o == 0 {
				o = most
			}
			out[m.ID] = [2]int{w, o}
		}
	}
	return out
}

// devinDeclaredImages is what Devin said of each model id's images, as
// devin.ModelsFlatten gives it, for a list saved before Devin was asked.
func devinDeclaredImages() map[string]*bool {
	out := map[string]*bool{}
	for _, f := range devinCached() {
		if v := f.Images(); v != nil {
			for _, id := range append([]string{f.UID}, f.Aliases...) {
				out[id] = v
			}
			for _, t := range f.Tiers() {
				if _, ok := out[f.UID+"-"+t]; !ok {
					out[f.UID+"-"+t] = v
				}
			}
		}
		for _, m := range f.Models {
			if m.ImageInput != nil {
				out[m.ID] = m.ImageInput
			}
		}
	}
	return out
}

// withDevinContexts fills in a saved list's windows and reply caps: Devin's own
// numbers over what is there, which an older magpie took from models.dev — its
// glm-5.2 at 1M where Devin gives 200K, its grok at 500K of reply where Devin
// gives 100K — and models.dev's for what Devin's list doesn't name, or a
// variant fetched before it was given its family's (claude-opus-5-5-high-fast
// has claude-opus-5-5's).
func withDevinContexts(ms []catalog.Model) []catalog.Model {
	declared := devinDeclared()
	images := devinDeclaredImages()
	out := slices.Clone(ms)
	for i, m := range out {
		if m.ImageInput == nil {
			out[i].ImageInput = images[m.ID]
		}
		// Devin's own numbers, over what an older magpie took from models.dev
		window, most := declared[m.ID][0], declared[m.ID][1]
		if window > 0 {
			out[i].Context = window
		}
		if most > 0 {
			out[i].Output = most
		}
		if out[i].Context > 0 && out[i].Output > 0 {
			continue
		}
		window, most = devin.Known(m.ID)
		if out[i].Context == 0 {
			out[i].Context = window
		}
		if out[i].Output == 0 {
			out[i].Output = most
		}
	}
	return out
}

var devinFamiliesCache struct {
	sync.Mutex
	at       time.Time
	families []devin.Family
	// failed is when the CLI last gave no list, and err what it said: a
	// CLI signed out, or one that can't reach Devin, is asked again only
	// after devin.FamiliesRetry, not on every call
	failed time.Time
	err    error
	// asking is the ask in flight; nil with none
	asking *inFlight
}

// DevinFamilies is the CLI's model list, kept a few minutes: the picker and
// the provider ask for it often and `devin models list` spawns a process
// that takes seconds (switching Claude Code's model took 5–10s while
// every state asked it anew). A list past its time is served as it is
// while it is read again in the background; only a caller with nothing
// known yet waits, and not one marked DevinNoWait.
func DevinFamilies(ctx context.Context) ([]devin.Family, error) {
	c := &devinFamiliesCache
	c.Lock()
	if len(c.families) > 0 {
		if time.Since(c.at) >= devin.FamiliesFresh && time.Since(c.failed) >= devin.FamiliesRetry {
			devinAskLocked()
		}
		f := c.families
		c.Unlock()
		return f, nil
	}
	if time.Since(c.failed) < devin.FamiliesRetry {
		err := c.err
		c.Unlock()
		return nil, err
	}
	done := devinAskLocked()
	c.Unlock()
	if ctx.Value(devin.NoWaitKey{}) != nil {
		return nil, devin.ErrAsking
	}
	ended, stop := done.ended()
	defer stop()
	select {
	case <-ended:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	c.Lock()
	defer c.Unlock()
	if len(c.families) > 0 {
		return c.families, nil
	}
	if c.err == nil {
		return nil, devin.ErrAsking
	}
	return nil, c.err
}

// devinAskLocked starts reading the CLI's list, unless a read is under
// way, and gives that read. devinFamiliesCache is held.
func devinAskLocked() *inFlight {
	c := &devinFamiliesCache
	if c.asking != nil {
		return c.asking
	}
	done := newInFlight()
	c.asking = done
	go func() {
		families, err := askDevinFamilies(context.Background())
		c.Lock()
		if err != nil {
			c.failed, c.err = time.Now(), err
		} else {
			c.families, c.at, c.failed, c.err = families, time.Now(), time.Time{}, nil
		}
		c.asking = nil
		done.end()
		c.Unlock()
	}()
	return done
}

// devinCached is the CLI list last read, without asking it again.
func devinCached() []devin.Family {
	devinFamiliesCache.Lock()
	defer devinFamiliesCache.Unlock()
	return devinFamiliesCache.families
}

// askDevinFamilies is the model list as the accounts signed in give it, the
// one in use first: an account magpie signed in is asked in its own home,
// not the CLI's, which may be signed out (蓝猫 on Discord: with only a
// magpie sign-in every request failed, as the family's id went to Devin
// unturned into a variant, until `devin auth login`). The CLI's own is
// asked last when it isn't among them, as it was before there were homes.
func askDevinFamilies(ctx context.Context) ([]devin.Family, error) {
	var homes []string
	for _, l := range devinLogins() {
		homes = append(homes, l.Home)
	}
	if !slices.Contains(homes, "") {
		homes = append(homes, "")
	}
	var first error
	for _, home := range homes {
		families, err := askDevinFamiliesAt(ctx, home)
		if err == nil {
			return families, nil
		}
		if first == nil {
			first = err
		}
		if ctx.Err() != nil {
			break
		}
	}
	return nil, first
}

// askDevinFamiliesAt is the model list of the account signed in in home
// ("" for the CLI's own).
func askDevinFamiliesAt(ctx context.Context, home string) ([]devin.Family, error) {
	path := devin.Executable()
	if path == "" {
		return nil, errors.New("devin is not installed")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := devinCommand(ctx, home, path, "models", "list", "--format", "json").Output()
	if err != nil {
		return nil, errorf("devin models list: %v", err)
	}
	families := devin.ParseModels(out)
	if len(families) == 0 {
		return nil, errors.New("devin models list: no models")
	}
	// which take images, which the list doesn't say
	return devin.WithImages(families, devinImagesAt(ctx, home)), nil
}

// DevinAuth is the key the CLI signed in with and the server its API is
// on, read from credentials.toml; WINDSURF_API_SERVER_URL moves the server,
// as it does the CLI's.
func DevinAuth() (key, server string, err error) { return DevinAuthAt("") }

// DevinAuthAt is DevinAuth for the account signed in in home, "" for the
// CLI's own.
func DevinAuthAt(home string) (key, server string, err error) {
	path := devin.CredentialsAt(home)
	b, err := readAccountFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if home != "" {
				return "", "", errors.New("this Devin account's sign-in is gone; add it again in magpie")
			}
			return "", "", errors.New("Devin isn't signed in; sign in from magpie's Providers page or run `devin auth login`")
		}
		return "", "", err
	}
	var c struct {
		Key    string `toml:"windsurf_api_key"`
		Server string `toml:"api_server_url"`
	}
	if err := edit.UnmarshalTOML(b, &c); err != nil {
		return "", "", fmt.Errorf("%s: %w", path, err)
	}
	if c.Key == "" {
		return "", "", errors.New("Devin isn't signed in: " + path + " has no key")
	}
	server = strings.TrimRight(c.Server, "/")
	if v := os.Getenv("WINDSURF_API_SERVER_URL"); v != "" {
		server = strings.TrimRight(v, "/")
	}
	if server == "" {
		server = devin.APIServer
	}
	return c.Key, server, nil
}

// DevinVariant is the model to ask Devin's API for: a family's name
// follows its newest model, which the API takes only as one of its
// variants — the one at the effort asked for, or at the nearest effort
// the family has; with none asked, the family's default. A family's fast
// run (claude-opus-5-5-fast) is likewise its fast variant at that effort
// (claude-opus-5-5-high-fast). A variant's own id (swe-2-medium, one an
// agent was set to) goes as it is, whatever effort is asked: its id is the
// effort it runs at.
func DevinVariant(ctx context.Context, model, effort string) string {
	families, err := DevinFamilies(ctx)
	if err != nil {
		return model
	}
	return devin.VariantIn(families, model, effort)
}
