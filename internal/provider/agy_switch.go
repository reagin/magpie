package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/provider/antigravity"
)

// Switching agy's own account (#1908), as magpie switches Codex's and
// Claude Code's (Provider.SwitchOnly): with "Only switch agy's sign-in" on
// for Antigravity CLI, picking one of its accounts signs agy, and the
// Antigravity app that reads the same keyring entry, in to it, and magpie
// serves no request on these accounts (KeptToAgent).
//
// The agy-cli plugin keeps agy's own account (its sign-in "agy", read
// from the keyring) and every other one in a home of its own
// (metadata.agyHome, whose agy keeps its sign-in in antigravity.TokenFile). A
// switch to one of those trades the two sign-ins: the account picked goes
// into the keyring, the one it replaces into the picked account's home,
// so both stay signed in and the next switch can bring it back. Step by
// step, and refused at the first that fails:
//
//  1. the keyring is read: a read that fails says nothing of who is in
//     it, so the switch is refused rather than taken for "no one";
//  2. a conversation agy or the Antigravity app is writing a turn to
//     (antigravity.TurnUnderWay) is a turn under way: refused, so no turn changes
//     account half-way, and so is anything running on agy's sign-in
//     (antigravity.QuitFirst);
//  3. the picked account's sign-in is renewed through Google with its own
//     refresh token, as the plugin renews it; Google refusing it means
//     the account is signed out, and refused here;
//  4. what the keyring holds is kept in a 0600 file first
//     (agy-keyring-backup.json, in magpie's folder);
//  5. the keyring is written in place and read back: one whose
//     id_token_email or refresh token isn't the account's is put back;
//  6. the replaced account goes into the picked one's home, and
//     plugin-auth.json and logins.json follow (agySwapAuth): a step
//     failing puts the keyring and the home back.
//
// No device id is touched, and nothing of the old Antigravity IDE (its
// state.vscdb) is either. The Antigravity app reads the keyring at start,
// so after a switch its Agents row offers a Restart (AgySwitchedAt). A
// switch the user picks that something running holds back is not refused
// in the GUI but made for them (SwitchLoginHow, agy_pick.go): around the
// Antigravity app when it alone runs and is idle, quit and opened again,
// or else once what runs has finished. magpie's own switches (agy_auto.go)
// never quit the app. Either ends agy's idle ACP servers that an editor
// such as Orca keeps running, which the editor starts again (agy_acp.go).

func agyParse(raw string) (antigravity.Stored, error) {
	var s antigravity.Stored
	if err := json.Unmarshal([]byte(raw), &s); err != nil || s.Token == nil {
		return antigravity.Stored{}, errors.New("not a sign-in agy stores")
	}
	if s.Email == "" {
		s.Email = claimString(jwtClaims(s.IDToken), "email")
	}
	return s, nil
}

// agyRenew has Google renew a sign-in's access token with its own
// refresh token, through Antigravity's client as the plugin renews it:
// the sign-in with the new token in it. Google turning the refresh token
// away means the account is signed out; failing to reach Google, the
// sign-in is taken as it is while its access token has a while to run.
func agyRenew(ctx context.Context, raw string) (string, error) {
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return "", errors.New("its sign-in can't be read")
	}
	s, err := agyParse(raw)
	if err != nil || s.RefreshToken() == "" {
		return "", errors.New("its sign-in can't be renewed: sign in to it again")
	}
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {s.RefreshToken()},
		"client_id": {antigravityApp.clientID}, "client_secret": {antigravityApp.clientSecret}}
	var fresh struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
		TokenType   string `json:"token_type"`
	}
	err = postToken(ctx, googleTokenURL, "application/x-www-form-urlencoded", []byte(form.Encode()), &fresh)
	var refused *tokenRefused
	switch {
	case errors.As(err, &refused) && refused.status >= 400 && refused.status < 500:
		return "", fmt.Errorf("Google no longer takes its sign-in (%s): sign in to it again", refused.msg)
	case err != nil || fresh.AccessToken == "":
		if e := s.Expiry(); !e.IsZero() && time.Until(e) > 5*time.Minute {
			return raw, nil
		}
		return "", errors.New("magpie couldn't renew its sign-in with Google, and it has run out; try again")
	}
	tok, _ := m["token"].(map[string]any)
	tok["access_token"] = fresh.AccessToken
	if fresh.TokenType != "" {
		tok["token_type"] = fresh.TokenType
	}
	if fresh.ExpiresIn > 0 {
		tok["expires_in"] = fresh.ExpiresIn
		tok["expiry"] = time.Now().Add(time.Duration(fresh.ExpiresIn) * time.Second).Format(time.RFC3339Nano)
	}
	b, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// agySwitchesKeyring says a switch of agy-cli's accounts is a switch of
// agy's own sign-in: the user ticked Only switch agy's sign-in. Unread,
// it isn't: the keyring is written only on the user's word.
func agySwitchesKeyring() bool {
	p, err := Find(antigravity.AgyCLIID)
	return err == nil && p.SwitchOnly && p.IsPlugin()
}

// AgyOn is the account agy is signed in to, read from where agy keeps its
// sign-in (agyKeyringHere: on Windows Credential Manager's
// gemini:antigravity), which the Antigravity app reads too: "" when none
// is stored. where names that store. It is read only with Only switch
// agy's sign-in on, as magpie reads and writes it then anyway: with it
// off, "", "", nil. magpie's own list can name another account when agy
// was signed in outside magpie (#1762), so `magpie accounts` shows this
// one beside it.
func AgyOn() (email, where string, err error) {
	if !agySwitchesKeyring() {
		return "", "", nil
	}
	kr, err := agyKeyringHere()
	if err != nil {
		return "", "agy's keyring", err
	}
	live, err := kr.Read()
	switch {
	case errors.Is(err, antigravity.ErrAgyNoEntry):
		return "", kr.Where(), nil
	case err != nil:
		return "", kr.Where(), err
	}
	s, err := agyParse(live)
	if err != nil {
		return "", kr.Where(), errors.New("it isn't a sign-in magpie can read")
	}
	return s.Email, kr.Where(), nil
}

// AgyOnHeld is AgyOn, read again once antigravity.OnFor has gone by. The keyring
// is read outside the lock, so a slow read holds no other caller up
// beyond its own.
func AgyOnHeld() (email, where string, err error) {
	if !agySwitchesKeyring() {
		return "", "", nil
	}
	h := &antigravity.OnHeld
	h.Lock()
	if !h.At.IsZero() && time.Since(h.At) < antigravity.OnFor {
		email, where, err = h.On, h.Where, h.Err
		h.Unlock()
		return email, where, err
	}
	gen := h.Gen
	h.Unlock()
	email, where, err = AgyOn()
	h.Lock()
	if h.Gen == gen {
		h.At, h.On, h.Where, h.Err = time.Now(), email, where, err
	}
	h.Unlock()
	return email, where, err
}

// MarkAgyOn marks, among agy-cli's accounts ls, the one agy is really
// signed in to as active, read from its keyring (AgyOnHeld), in place of
// magpie's own pick, which says only what magpie last did (#1762). The
// GUI's rows show it, as `magpie accounts agy-cli` does. A keyring that
// can't be read leaves ls as it is and says why.
func MarkAgyOn(ls []Login) antigravity.AgySignIn {
	on, where, err := AgyOnHeld()
	if err != nil {
		return antigravity.AgySignIn{Unread: fmt.Sprintf("%s: %v", where, err)}
	}
	if on == "" {
		return antigravity.AgySignIn{}
	}
	out := antigravity.AgySignIn{On: on}
	for i := range ls {
		if ls[i].Active && !strings.EqualFold(ls[i].User, on) && out.Picked == "" {
			out.Picked = ls[i].User
		}
		ls[i].Active = strings.EqualFold(strings.TrimSpace(ls[i].User), on)
	}
	return out
}

// AntigravitySwitchesAs is the subscription a switch of Antigravity's
// accounts switches, from the CLI or the GUI alike: "antigravity" while
// its built-in or the withdrawn Antigravity plugin serves them. Once the
// built-in is retired its saved list serves nothing, and reordering it
// moved neither agy nor the Antigravity app while saying it had (#1762):
// agy's sign-in is switched as agy-cli's, with Only switch agy's sign-in
// on, which writes the keyring entry both read. With agy-cli not added,
// or that off, the switch is refused, saying which.
func AntigravitySwitchesAs() (string, error) {
	if _, own := pluginOfAgent("antigravity"); own || !BuiltinRetired("antigravity") {
		return "antigravity", nil
	}
	id := PluginID(antigravity.AgyCLIID)
	if _, ok := PluginOf(id); !ok {
		return "", errors.New("Antigravity's built-in is retired and its saved accounts serve nothing; agy's accounts are agy-cli's, which isn't added: magpie accounts add antigravity adds it; nothing was changed")
	}
	if !agySwitchesKeyring() {
		return "", errors.New("Antigravity's built-in is retired and its saved accounts serve nothing; agy and the Antigravity app are switched as agy-cli's accounts with Only switch agy's sign-in on: magpie accounts switch-only agy-cli on; nothing was changed")
	}
	return id, nil
}

// switchAgyLogin signs agy in to user, one of agy-cli's accounts.
func switchAgyLogin(pp plugin.Provider, user string) error {
	agent := pluginAgent(pp)
	if moved, err := agySettleOwn(agent); err != nil {
		return err
	} else if moved {
		// pp's accounts are as plugin-auth.json was before: read again
		for _, c := range plugin.Cached() {
			if c.ID == pp.ID {
				pp = c
			}
		}
	}
	ls := pluginSide(pp)
	i := -1
	for j, l := range ls {
		if strings.EqualFold(l.User, user) {
			i = j
			break
		}
	}
	if i < 0 {
		return fmt.Errorf("no %s account %q", pp.Name, user)
	}
	key := ls[i].saved.Home
	auths, err := plugin.AuthEntries()
	if err != nil {
		return err
	}
	raw, ok := auths[key]
	if !ok {
		return fmt.Errorf("no %s account %q", pp.Name, user)
	}
	email, homeID := antigravity.AuthOf(raw)
	if homeID == "" { // agy's own already: only the list's order moves
		// unless agy was signed in to another account since, outside
		// magpie: the list's order would then say agy is on an account
		// it isn't, and magpie has no sign-in of it to give agy (#1762)
		on, where, err := AgyOn()
		if err != nil {
			return fmt.Errorf("magpie couldn't read agy's sign-in in %s, so it doesn't know who agy is signed in to; nothing was changed (%v)", where, err)
		}
		if want := firstNonEmpty(email, user); on != "" && !strings.EqualFold(on, want) {
			return fmt.Errorf("agy is signed in to %s, not %s: it was signed in outside magpie, which kept no sign-in of %s to give it; sign in to %s again (magpie accounts add antigravity); nothing was changed", on, want, want, want)
		}
		if err := switchSideLogin(agent, user, ls); err != nil {
			return err
		}
		antigravity.PickDone() // a pick held for later is replaced by this one
		return nil
	}
	home := antigravity.AccountHome(homeID)
	if home == "" {
		return fmt.Errorf("%s's sign-in names no home magpie knows", user)
	}
	kr, err := agyKeyringHere()
	if err != nil {
		return err
	}
	live, err := kr.Read()
	switch {
	case errors.Is(err, antigravity.ErrAgyNoEntry):
		live = ""
	case err != nil:
		return fmt.Errorf("magpie couldn't read agy's sign-in in %s, so it doesn't know who agy is signed in to; nothing was changed (%v)", kr.Where(), err)
	}
	var old antigravity.Stored
	if live != "" {
		if old, err = agyParse(live); err != nil {
			return fmt.Errorf("agy's sign-in in %s isn't one magpie can read; nothing was changed", kr.Where())
		}
	}
	if f := antigravity.TurnUnderWay(home); f != "" && !antigravity.TurnRefused(home) {
		return &antigravity.AgyTurnError{File: f}
	}
	// one running keeps its account and writes it back over the switch
	lc, lcancel := context.WithTimeout(context.Background(), 20*time.Second)
	err = antigravity.QuitFirst(lc)
	lcancel()
	if err != nil {
		return err
	}
	file := agyFileStore{path: antigravity.TokenFile(home)}
	cur, err := file.Read()
	if err != nil {
		return fmt.Errorf("%s's sign-in can't be read; sign in to it again", user)
	}
	if s, err := agyParse(cur); err != nil || s.Email != "" && email != "" && !strings.EqualFold(s.Email, email) {
		return fmt.Errorf("%s's home holds another account's sign-in; nothing was changed", user)
	}
	ctx, cancel := context.WithTimeout(ViaLogin(context.Background(), antigravity.AgyCLIID, user), 30*time.Second)
	defer cancel()
	fresh, err := agyRenew(ctx, cur)
	if err != nil {
		return fmt.Errorf("%s: %w", user, err)
	}
	want, _ := agyParse(fresh)
	if want.Email == "" {
		want.Email = email
	}
	if fresh != cur {
		if err := file.Write(fresh); err != nil {
			return err
		}
	}
	if live != "" {
		if err := writePrivateQuiet(antigravity.BackupPath(), []byte(live)); err != nil {
			return fmt.Errorf("magpie couldn't keep a copy of agy's sign-in first; nothing was changed (%v)", err)
		}
	}
	putBack := func() {
		if live == "" {
			return
		}
		if err := kr.Write(live); err != nil {
			log.Printf("agy: putting back the sign-in agy had: %v (a copy is in %s)", err, antigravity.BackupPath())
		}
	}
	at := time.Now().UTC()
	if err := kr.Write(fresh); err != nil {
		putBack()
		return fmt.Errorf("%s didn't take %s's sign-in: %w", kr.Where(), user, err)
	}
	back, err := kr.Read()
	got, perr := agyParse(back)
	if err != nil || perr != nil || !strings.EqualFold(got.Email, want.Email) || got.RefreshToken() != want.RefreshToken() {
		putBack()
		return fmt.Errorf("%s didn't keep %s's sign-in; agy is left on the account it had", kr.Where(), user)
	}
	if live != "" {
		if err := file.Write(live); err != nil {
			putBack()
			return fmt.Errorf("magpie couldn't keep %s's sign-in, so agy is left on it: %w", firstNonEmpty(old.Email, "the account agy had"), err)
		}
	}
	if err := agySwapAuth(agent, key, want.Email, old.Email, homeID); err != nil {
		putBack()
		_ = file.Write(fresh)
		return err
	}
	_ = writePrivateQuiet(antigravity.SwitchedPath(), []byte(time.Now().UTC().Format(time.RFC3339Nano)))
	// with no line for this switch, the next one finds agy on an account
	// the record doesn't know, and the calls between go unnamed
	if err := antigravity.NoteAgySwitch(antigravity.AgySwitch{At: at, From: old.Email, To: want.Email}); err != nil {
		log.Printf("agy: noting the switch for Usage: %v", err)
	}
	log.Printf("agy: signed in to %s (was %s)", want.Email, firstNonEmpty(old.Email, "no one"))
	antigravity.PickDone() // a pick held for later is replaced by this one
	return nil
}

// agySwapAuth has plugin-auth.json and logins.json follow a switch: the
// account at key (home homeID) is now agy's own, and the one agy had
// (was, "" for none) lives in homeID. With an own sign-in listed, the two
// trade names, and logins.json's records trade keys, so each account
// keeps what it had (on, its id, its plan); with none, key becomes agy's
// own and the one agy had gets a key of its own, unless it is listed
// already. The account agy is now on goes first.
func agySwapAuth(agent, key, now, was, homeID string) error {
	ownKey := ""
	err := plugin.EditAuth(func(m map[string]json.RawMessage) (bool, error) {
		if _, ok := m[key]; !ok {
			return false, errors.New("the account was signed out meanwhile")
		}
		listed := ""
		for k, raw := range m {
			if !antigravity.CLIKey(k) || k == key {
				continue
			}
			e, h := antigravity.AuthOf(raw)
			if h == "" && ownKey == "" {
				ownKey = k
			} else if was != "" && strings.EqualFold(e, was) {
				listed = k
			}
		}
		set := func(k string, f func(a map[string]any, md map[string]any)) error {
			var a map[string]any
			if err := json.Unmarshal(m[k], &a); err != nil {
				return err
			}
			md, _ := a["metadata"].(map[string]any)
			if md == nil {
				md = map[string]any{}
			}
			f(a, md)
			a["metadata"] = md
			b, err := json.Marshal(a)
			m[k] = b
			return err
		}
		if ownKey != "" {
			if err := set(ownKey, func(_, md map[string]any) { md["email"] = now }); err != nil {
				return false, err
			}
			if was == "" || listed != "" || strings.EqualFold(was, now) {
				delete(m, key) // its home holds no other account
				return true, nil
			}
			return true, set(key, func(_, md map[string]any) { md["email"] = was })
		}
		ownKey = key
		home := map[string]any{}
		_ = json.Unmarshal(m[key], &home)
		if err := set(key, func(a, md map[string]any) {
			a["key"] = "agy"
			md["email"] = now
			delete(md, "agyHome")
		}); err != nil {
			return false, err
		}
		// agy was on the picked account already (signed in to it outside
		// magpie): listed once, as agy's own (#8429)
		if was != "" && listed == "" && !strings.EqualFold(was, now) {
			hk, _ := home["key"].(string)
			b, _ := json.Marshal(map[string]any{"type": firstNonEmpty(str(home["type"]), "api"), "key": firstNonEmpty(hk, "agy:"+homeID),
				"metadata": map[string]any{"email": was, "agyHome": homeID}})
			m[antigravity.AgyCLIID+"#"+antigravity.Slot()] = b
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	loginsMu.Lock()
	defer loginsMu.Unlock()
	ls := readLogins()
	o, t := -1, -1
	for j, l := range ls {
		if l.Agent != agent {
			continue
		}
		switch l.Home {
		case ownKey:
			o = j
		case key:
			t = j
		}
	}
	first := t
	if ownKey == key {
		first = o // the picked account became agy's own, its record found as that (#8372)
	}
	if o >= 0 && t >= 0 && ownKey != key {
		ls[o].Home, ls[t].Home = key, ownKey
	}
	for j := range ls {
		if ls[j].Agent == agent {
			if ls[j].First && j != first {
				ls[j].On = true // the one it replaces is next in line
			}
			ls[j].First = j == first
		}
	}
	return writeLogins(ls)
}

// agySettleOwn has agy-cli's own sign-in in plugin-auth.json (the one
// with no home, which names whoever agy's keyring holds) name the account
// agy is on, before a switch: agy signed in to another account outside
// magpie leaves it naming one agy no longer holds, which the plugin
// serves from the sign-in it kept of it (antigravity.KeptID). A switch then traded
// that name for the picked account's, as though agy had held it, and the
// account was dropped from the list, or the one agy held was listed
// twice (qq101251 on GitHub, #8429). Such an account gets a home of its
// own instead, with a copy of its kept sign-in, as any account added
// with "Add another Google account" has; with none kept, its home is
// empty and switching to it says to sign in to it again. Its record in
// logins.json follows it, and the account agy holds is the one magpie
// has picked. It is done only when the account agy holds is listed with
// a home of its own: agy on an account magpie doesn't list leaves the
// own sign-in as it is, and a switch to it says agy was signed in
// outside magpie (#1762). A keyring that can't be read changes nothing:
// the switch reads it again and says why.
func agySettleOwn(agent string) (bool, error) {
	on, _, err := AgyOn()
	if err != nil || on == "" {
		return false, nil
	}
	moved := map[string]string{} // old key: new key
	err = plugin.EditAuth(func(m map[string]json.RawMessage) (bool, error) {
		listed := false
		for k, raw := range m {
			if email, h := antigravity.AuthOf(raw); antigravity.CLIKey(k) && h != "" && strings.EqualFold(email, on) {
				listed = true
			}
		}
		if !listed {
			return false, nil
		}
		for k, raw := range m {
			email, h := antigravity.AuthOf(raw)
			if !antigravity.CLIKey(k) || h != "" || email == "" || strings.EqualFold(email, on) {
				continue
			}
			id := antigravity.NewHomeID()
			home := antigravity.AccountHome(id)
			kept := antigravity.TokenFile(antigravity.AccountHome(antigravity.KeptID(email)))
			if b, rerr := os.ReadFile(kept); rerr != nil {
				log.Printf("agy: %s, listed as agy's own while agy is signed in to %s, has no sign-in kept (%v); it is listed with none, to be signed in to again", email, on, rerr)
			} else if s, perr := agyParse(strings.TrimSpace(string(b))); perr != nil || !strings.EqualFold(s.Email, email) {
				log.Printf("agy: %s, listed as agy's own while agy is signed in to %s, has no sign-in of its own kept in %s; it is listed with none, to be signed in to again", email, on, kept)
			} else if werr := (agyFileStore{path: antigravity.TokenFile(home)}).Write(strings.TrimSpace(string(b))); werr != nil {
				return false, fmt.Errorf("magpie couldn't give %s a home of its own; nothing was changed (%v)", email, werr)
			}
			var a map[string]any
			if err := json.Unmarshal(raw, &a); err != nil {
				return false, err
			}
			md, _ := a["metadata"].(map[string]any)
			if md == nil {
				md = map[string]any{}
			}
			md["agyHome"] = id
			a["metadata"] = md
			a["key"] = "agy:" + id
			b, err := json.Marshal(a)
			if err != nil {
				return false, err
			}
			nk := antigravity.AgyCLIID + "#" + antigravity.Slot()
			for m[nk] != nil {
				nk = antigravity.AgyCLIID + "#" + antigravity.Slot()
			}
			delete(m, k)
			m[nk] = b
			moved[k] = nk
			log.Printf("agy: %s was listed as agy's own while agy is signed in to %s; it has a home of its own now", email, on)
		}
		return len(moved) > 0, nil
	})
	if err != nil || len(moved) == 0 {
		return false, err
	}
	loginsMu.Lock()
	defer loginsMu.Unlock()
	ls := readLogins()
	held := slices.IndexFunc(ls, func(l savedLogin) bool { return l.Agent == agent && strings.EqualFold(l.User, on) })
	for j := range ls {
		if ls[j].Agent != agent {
			continue
		}
		if nk, ok := moved[ls[j].Home]; ok {
			ls[j].Home = nk
		}
		if held >= 0 {
			if ls[j].First && j != held {
				ls[j].On = true
			}
			ls[j].First = j == held
		}
	}
	return true, writeLogins(ls)
}
