package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"

	"github.com/yetone/magpie/internal/platform/lastgood"
)

// Prompt is a question a sign-in method asks before it starts.
type Prompt struct {
	Type    string `json:"type"` // text, select, password (text typed unseen, #1982)
	Key     string `json:"key"`
	Message string `json:"message"`
	// Messages, an option's Labels and Hints are those words by the
	// window's language, as Method.Labels
	Messages    map[string]string `json:"messages,omitempty"`
	Placeholder string            `json:"placeholder,omitempty"`
	Options     []struct {
		Label  string            `json:"label"`
		Value  string            `json:"value"`
		Hint   string            `json:"hint,omitempty"`
		Labels map[string]string `json:"labels,omitempty"`
		Hints  map[string]string `json:"hints,omitempty"`
	} `json:"options,omitempty"`
}

// NextPrompt is the method's next question given the answers so far; nil
// when it has asked them all.
func NextPrompt(ctx context.Context, provider string, method int, inputs map[string]string) (*Prompt, error) {
	var r struct {
		Prompt *Prompt `json:"prompt"`
	}
	err := Call(ctx, "prompt", map[string]any{"provider": provider, "method": method, "inputs": inputs}, &r)
	return r.Prompt, err
}

// Validate is what the method says is wrong with value as the answer to
// key, "" when nothing is.
func Validate(ctx context.Context, provider string, method int, key, value string) (string, error) {
	var r struct {
		Error *string `json:"error"`
	}
	if err := Call(ctx, "validate", map[string]any{"provider": provider, "method": method, "key": key, "value": value}, &r); err != nil {
		return "", err
	}
	if r.Error == nil {
		return "", nil
	}
	return *r.Error, nil
}

// Authorization is an OAuth sign-in begun: the page to open, and whether
// the plugin waits for it itself ("auto") or needs the code the page
// shows pasted back ("code").
type Authorization struct {
	Session      string `json:"session"`
	URL          string `json:"url"`
	Instructions string `json:"instructions"`
	Method       string `json:"method"`
	// Opened is a page the plugin (its vendor's CLI) opened already, not
	// to be opened again
	Opened bool `json:"opened"`
}

// NewAccount is the account a sign-in goes to when it is a new one: the
// provider's own id while nothing is kept there. A sign-in to an account
// already signed in replaces that one's instead.
const NewAccount = "new"

// Authorize begins an OAuth sign-in to account (a key, or NewAccount),
// through the proxy ctx names (netproxy.With): the plugin's requests for
// it, there and in Finish, go through that one (#1663).
// A plugin that can't start one says why ({ type: "failed", error }), and
// that is the error (plugins#658).
func Authorize(ctx context.Context, provider string, method int, inputs map[string]string, account string) (Authorization, error) {
	return authorize(ctx, provider, method, inputs, account, "")
}

// AuthorizeAgain is Authorize for a new account, started for the account
// again (its key) from that account's row: the sign-in is kept there when
// it is that account (the same name, or what the plugin's auth.same says),
// and goes beside it, or to the account it is, when it isn't. A WorkBuddy
// account its vendor now named another way was added again under the new
// name, its own row still saying to sign in again (Yanzhongixuy on X).
func AuthorizeAgain(ctx context.Context, provider string, method int, inputs map[string]string, again string) (Authorization, error) {
	return authorize(ctx, provider, method, inputs, NewAccount, again)
}

func authorize(ctx context.Context, provider string, method int, inputs map[string]string, account, again string) (Authorization, error) {
	var r struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
		Authorization
	}
	args := map[string]any{"provider": provider, "method": method, "inputs": inputs, "account": account, "proxy": proxyOf(ctx)}
	if again != "" {
		args["again"] = again
	}
	if err := Call(ctx, "authorize", args, &r); err != nil {
		return Authorization{}, err
	}
	if !r.OK {
		return Authorization{}, failure(r.Error)
	}
	return r.Authorization, nil
}

// Saved is where a sign-in was kept: the provider (a plugin may sign in
// to another than asked) and the account's key.
type Saved struct {
	Provider string `json:"provider"`
	Account  string `json:"account"`
}

// ErrFailed is a sign-in the plugin says failed.
var ErrFailed = errors.New("the sign-in failed")

// failure is ErrFailed with why, where the plugin told it.
func failure(why string) error {
	if why == "" {
		return ErrFailed
	}
	return fmt.Errorf("%w: %s", ErrFailed, why)
}

// Finish waits for an OAuth sign-in to finish: an "auto" one on its own,
// a "code" one with the code pasted back, through the proxy Authorize was
// given. It gives where the sign-in was saved.
func Finish(ctx context.Context, session, code string) (Saved, error) {
	var r struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
		Saved
	}
	if err := Call(ctx, "callback", map[string]any{"session": session, "code": code}, &r); err != nil {
		return Saved{}, err
	}
	if !r.OK {
		return Saved{}, failure(r.Error)
	}
	return r.Saved, nil
}

// APIKey signs in to account (a key, or NewAccount) with a key, as an
// "api" method does, through the proxy ctx names.
func APIKey(ctx context.Context, provider string, method int, inputs map[string]string, key, account string) (Saved, error) {
	return apiKey(ctx, provider, method, inputs, key, account, "")
}

// APIKeyAgain is APIKey for a new account, started for the account again
// (its key), as AuthorizeAgain.
func APIKeyAgain(ctx context.Context, provider string, method int, inputs map[string]string, key, again string) (Saved, error) {
	return apiKey(ctx, provider, method, inputs, key, NewAccount, again)
}

func apiKey(ctx context.Context, provider string, method int, inputs map[string]string, key, account, again string) (Saved, error) {
	var r struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
		Saved
	}
	args := map[string]any{"provider": provider, "method": method, "inputs": inputs, "key": key, "account": account, "proxy": proxyOf(ctx)}
	if again != "" {
		args["again"] = again
	}
	if err := Call(ctx, "apiKey", args, &r); err != nil {
		return Saved{}, err
	}
	if !r.OK {
		return Saved{}, failure(r.Error)
	}
	return r.Saved, nil
}

// Imported is one account a plugin's import from a file gave: Status
// "added", "updated" (the account was signed in already) or "failed",
// with why; Provider and Account are where it is kept.
type Imported struct {
	Status   string `json:"status"`
	User     string `json:"user"`
	Error    string `json:"error"`
	Provider string `json:"provider"`
	Account  string `json:"account"`
}

// ImportFiles hands the texts of the files the user picked to provider's
// import hook (auth.import) and keeps each account it took, through the
// proxy ctx carries.
func ImportFiles(ctx context.Context, provider string, texts []string) ([]Imported, error) {
	var r struct {
		Results []Imported `json:"results"`
	}
	if err := Call(ctx, "importFiles", map[string]any{"provider": provider, "texts": texts, "proxy": proxyOf(ctx)}, &r); err != nil {
		return nil, err
	}
	return r.Results, nil
}

// CLI is a vendor CLI a plugin can install: its name, and how a person
// installs it, told when the plugin's install fails ("" for none said).
type CLI struct {
	Name   string `json:"name"`
	Manual string `json:"manual,omitempty"`
}

// CLIInstalled asks the plugin whether the CLI its Provider.CLI names is
// on this machine.
func CLIInstalled(ctx context.Context, provider string) (bool, error) {
	var r struct {
		Installed bool `json:"installed"`
	}
	if err := Call(ctx, "cliInstalled", map[string]any{"provider": provider}, &r); err != nil {
		return false, err
	}
	return r.Installed, nil
}

// InstallCLI has the plugin install the CLI its Provider.CLI names,
// through the proxy ctx carries; it returns once the plugin says it is
// there, or why not.
func InstallCLI(ctx context.Context, provider string) error {
	return Call(ctx, "installCli", map[string]any{"provider": provider, "proxy": proxyOf(ctx)}, nil)
}

// SignOut forgets one account of the provider's, every one when account
// is "".
func SignOut(ctx context.Context, provider, account string) error {
	if Running() {
		return Call(ctx, "signOut", map[string]any{"provider": provider, "account": account}, nil)
	}
	unlock := lockAuth()
	defer unlock()
	var m map[string]json.RawMessage
	b, err := readAuthFile()
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err // sign-ins that don't read are not written over
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	for k := range m {
		if k == account || account == "" && ProviderOf(k) == provider {
			delete(m, k)
		}
	}
	b, _ = json.MarshalIndent(m, "", "  ")
	if err := lastgood.Keep(AuthPath(), validAuth, 0o600); err != nil {
		return err
	}
	if err := writeWhole(AuthPath(), append(b, '\n')); err != nil {
		return err
	}
	changed()
	return nil
}

// Import keeps auth (a plugin-auth.json entry) as one more of provider's
// accounts — or, the same account as one kept already, in its place — and
// gives the account's key. The plugin's host is started for it: it alone
// writes the file while it runs.
func Import(ctx context.Context, provider string, auth map[string]any) (string, error) {
	var r struct {
		Account string `json:"account"`
	}
	if err := Call(ctx, "import", map[string]any{"provider": provider, "auth": auth}, &r); err != nil {
		return "", err
	}
	return r.Account, nil
}

// Take gives provider's accounts named by keys (every one when there are
// none) and signs them out in one step, so the plugin renews none of their
// tokens after it gave them.
func Take(ctx context.Context, provider string, keys []string) (map[string]map[string]any, error) {
	var r struct {
		Auths map[string]map[string]any `json:"auths"`
	}
	if err := Call(ctx, "take", map[string]any{"provider": provider, "accounts": keys}, &r); err != nil {
		return nil, err
	}
	return r.Auths, nil
}

// Restore puts auth back as provider's account key.
func Restore(ctx context.Context, provider, key string, auth map[string]any) error {
	return Call(ctx, "import", map[string]any{"provider": provider, "key": key, "auth": auth}, nil)
}
