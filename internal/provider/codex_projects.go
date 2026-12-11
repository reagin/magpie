package provider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash/maphash"
	"io"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/edit"
	"github.com/yetone/magpie/internal/platform/steady"
	"github.com/yetone/magpie/internal/provider/codex"
)

// The Codex desktop app (26.1103 and on) keeps its sidebar's projects per
// signed-in ChatGPT identity, in $CODEX_HOME/.codex-global-state.json under
// electron-account-renderer-state-v1: {owner, inactive: {<hash>: {atoms,
// globals}}}. The owner's projects sit at the file's top level; each other
// identity's are parked under inactive, keyed by the sha256 hex of
// JSON.stringify([chatgpt_user_id, chatgpt_account_id]). When the app's
// account changes (magpie's switch: auth.json, then the app-server's
// restart) it parks the old identity's projects and loads the new one's,
// and an identity that never had the app open has none: the user's
// projects "disappear" on every switch to another account
// (Michael25651150 on X; #5497, #5602, #5702, #5874).
//
// The app reads the file only as it starts and holds it in memory, so a
// write while it runs is lost (it writes its own over it). So while the
// app is closed magpie gives every identity, those of its saved Codex
// logins and those the file has, one list (shareCodexProjects): each
// identity's projects together, a folder once, less what the user
// removed. A project a look saw on an identity and the next look doesn't
// was removed there, and goes from every identity rather than coming
// back from another (codex-projects.json keeps what was seen). The app
// then loads the list on its next switch to any account. Projects added
// or removed while the app runs reach the other accounts once it is
// closed. With no account at all (magpie's takeover, when Codex's
// provider takes no ChatGPT account) the app shows no projects, by its
// own rule; they come back with the account.

// codexRendererOwner is the app's key for the identity an auth.json is
// signed in to, "" when it has no ChatGPT identity.
func codexRendererOwner(auth []byte) string {
	var a codexAuth
	if json.Unmarshal(auth, &a) != nil || a.AuthMode == "apikey" {
		return ""
	}
	claims := jwtClaims(a.Tokens.IDToken)
	user := claimString(claims, "https://api.openai.com/auth", "chatgpt_user_id")
	account := claimString(claims, "https://api.openai.com/auth", "chatgpt_account_id")
	if account == "" {
		account = a.Tokens.AccountID
	}
	if user == "" || account == "" {
		return ""
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false) // JSON.stringify's bytes
	if enc.Encode([]string{user, account}) != nil {
		return ""
	}
	sum := sha256.Sum256(bytes.TrimSuffix(b.Bytes(), []byte("\n")))
	return hex.EncodeToString(sum[:])
}

func codexIdentityOf(auth []byte) codex.Identity {
	var a codexAuth
	if json.Unmarshal(auth, &a) != nil {
		return codex.Identity{}
	}
	claims := jwtClaims(a.Tokens.IDToken)
	acc := claimString(claims, "https://api.openai.com/auth", "chatgpt_account_id")
	if acc == "" {
		acc = a.Tokens.AccountID
	}
	return codex.Identity{User: claimString(claims, "https://api.openai.com/auth", "chatgpt_user_id"), Account: acc}
}

// codexProjectsRecordPath is what shareCodexProjects last saw of each
// identity's projects, so a project the user removed is told apart from
// one an account never had.
func codexProjectsRecordPath() string {
	return appdir.Join(filepath.Dir(Path()), "codex-projects.json")
}

// shareCodexProjects gives every Codex identity in the Codex app's state
// file at home, and every one of auths (auth.json bytes), one list of
// projects: every identity's, less those the user removed. A project the
// record (at recordPath) saw on an identity that no longer has it was
// removed there, and goes from every identity, as do other projects of
// its folders, unless the user added it again on some identity since. It
// says how many identities it changed. The app must be closed: it writes
// its own over the file. A file that can't be read or parsed, or has no
// per-identity state, is left as it is, as is everything when the record
// can't be read.
func shareCodexProjects(home string, auths [][]byte, recordPath string) (int, error) {
	path := codex.GlobalStatePath(home)
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	var top map[string]json.RawMessage
	if json.Unmarshal(raw, &top) != nil || top == nil {
		return 0, codex.ErrCodexStateUnknown
	}
	rs, ok := top[codex.RendererKey]
	if !ok {
		return 0, nil // an app before per-identity projects
	}
	var r struct {
		Owner    *string                    `json:"owner"`
		Inactive map[string]json.RawMessage `json:"inactive"`
	}
	if json.Unmarshal(rs, &r) != nil {
		return 0, codex.ErrCodexStateUnknown
	}
	var keep map[string]json.RawMessage // the whole renderer object, unknown fields kept
	if json.Unmarshal(rs, &keep) != nil {
		return 0, codex.ErrCodexStateUnknown
	}
	prev, prevRaw, err := codex.ReadCodexProjectsRecord(recordPath)
	if err != nil {
		return 0, err
	}
	owner := ""
	if r.Owner != nil {
		owner = *r.Owner
	}
	snaps := map[string]map[string]json.RawMessage{} // hash → globals
	parked := map[string]map[string]json.RawMessage{}
	for h, v := range r.Inactive {
		var s map[string]json.RawMessage
		if json.Unmarshal(v, &s) != nil || s == nil {
			return 0, codex.ErrCodexStateUnknown
		}
		var g map[string]json.RawMessage
		if gs, ok := s["globals"]; ok && json.Unmarshal(gs, &g) != nil {
			return 0, codex.ErrCodexStateUnknown
		}
		parked[h], snaps[h] = s, g
	}
	if owner != "" {
		snaps[owner] = top // the owner's globals are the file's own
	}
	// every identity, the one signed in first: its copy of a project wins
	ident := map[string]codex.Identity{}
	var order []string
	if owner != "" {
		order = append(order, owner)
	}
	for _, h := range slices.Sorted(maps.Keys(parked)) {
		if h != owner {
			order = append(order, h)
		}
	}
	for _, a := range auths {
		h := codexRendererOwner(a)
		if h == "" {
			continue
		}
		if _, ok := ident[h]; !ok {
			ident[h] = codexIdentityOf(a)
		}
		if !slices.Contains(order, h) {
			order = append(order, h)
		}
	}

	// what the user removed since the record, and added
	cur := map[string]map[string]json.RawMessage{}
	for _, h := range order {
		lp, has, err := codex.LocalProjects(snaps[h])
		if err != nil {
			return 0, err
		}
		if has {
			cur[h] = lp
		}
	}
	removedIDs, removedRoots := map[string]bool{}, map[string]bool{}
	addedIDs, addedRoots := map[string]bool{}, map[string]bool{}
	for h, lp := range cur {
		was, ok := prev[h]
		if !ok {
			continue // never seen: nothing it has was added or removed
		}
		for id, root := range was {
			if _, still := lp[id]; !still {
				removedIDs[id] = true
				if root != "" {
					removedRoots[root] = true
				}
			}
		}
		for id, p := range lp {
			if _, had := was[id]; !had {
				addedIDs[id] = true
				if k := codex.RootKey(p); k != "" {
					addedRoots[k] = true
				}
			}
		}
	}
	gone := func(id string, p json.RawMessage) bool {
		if addedIDs[id] {
			return false // added again since: the user's latest word
		}
		k := codex.RootKey(p)
		if k != "" && addedRoots[k] {
			return false
		}
		return removedIDs[id] || (k != "" && removedRoots[k])
	}

	// the shared list, in the order the identities show them
	union := map[string]json.RawMessage{}
	var seq []string
	for _, h := range order {
		lp := cur[h]
		var po []string
		_ = json.Unmarshal(snaps[h]["project-order"], &po)
		ids := slices.Clone(po)
		ids = append(ids, slices.Sorted(maps.Keys(lp))...)
		for _, id := range ids {
			p, ok := lp[id]
			if !ok || gone(id, p) {
				continue
			}
			if _, ok := union[id]; !ok {
				union[id] = p
				seq = append(seq, id)
			}
		}
	}

	changed := 0
	after := map[string]map[string]string{} // the record to keep
	for _, h := range order {
		if h == "" {
			continue
		}
		g := snaps[h]
		ng, did, err := codex.SharedGlobals(g, h, ident[h], union, seq, gone, order, snaps)
		if err != nil {
			return 0, err
		}
		if lp, has, _ := codex.LocalProjects(ng); has {
			rec := map[string]string{}
			for id, p := range lp {
				rec[id] = codex.RootKey(p)
			}
			after[h] = rec
		}
		if !did {
			continue
		}
		changed++
		if h == owner {
			maps.Copy(top, ng)
			for k := range top {
				if _, ok := ng[k]; !ok && slices.Contains(codex.ProjectKeys, k) {
					delete(top, k)
				}
			}
			continue
		}
		s := parked[h]
		if s == nil {
			s = map[string]json.RawMessage{"atoms": json.RawMessage("{}")}
		}
		gb, err := json.Marshal(ng)
		if err != nil {
			return 0, err
		}
		s["globals"] = gb
		sb, err := json.Marshal(s)
		if err != nil {
			return 0, err
		}
		if r.Inactive == nil {
			r.Inactive = map[string]json.RawMessage{}
		}
		r.Inactive[h] = sb
	}
	saveRecord := func() error {
		b, err := json.Marshal(codex.ProjectsRecord{Identities: after})
		if err != nil || bytes.Equal(b, prevRaw) {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(recordPath), 0o700); err != nil {
			return err
		}
		return steady.WriteFile(recordPath, b, 0o600)
	}
	if changed == 0 {
		return 0, saveRecord()
	}
	ib, err := json.Marshal(r.Inactive)
	if err != nil {
		return 0, err
	}
	keep["inactive"] = ib
	kb, err := json.Marshal(keep)
	if err != nil {
		return 0, err
	}
	top[codex.RendererKey] = kb
	out, err := json.Marshal(top)
	if err != nil {
		return 0, err
	}
	target, err := edit.Target(path) // a symlink stays, its target written
	if err != nil {
		return 0, err
	}
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(target); err == nil {
		mode = fi.Mode().Perm()
	}
	// the file as it was, once, beside it: magpie's write can be undone
	backup := target + ".magpie-before-projects"
	if _, err := os.Lstat(backup); errors.Is(err, os.ErrNotExist) {
		if err := steady.WriteFile(backup, raw, mode); err != nil {
			return 0, err
		}
	}
	// the app opened meanwhile: its own state wins, and the record waits
	// for the next look
	if now, err := os.ReadFile(target); err != nil || !bytes.Equal(now, raw) {
		return 0, nil
	}
	if err := steady.WriteFile(target, out, mode); err != nil {
		return 0, err
	}
	return changed, saveRecord()
}

// codexProjectAuths is the auth.json of every Codex identity magpie knows
// on this computer: the one signed in now and each saved login's.
func codexProjectAuths() [][]byte {
	var out [][]byte
	if b, err := readAccountFile(codexAuthPath()); err == nil {
		out = append(out, b)
	}
	for _, l := range sharedLogins() {
		if l.Agent == "codex" && len(l.Auth) > 0 {
			out = append(out, l.Auth)
		}
	}
	return out
}

// CodexAppClosed gives all of Codex's accounts one list of projects in
// the Codex app (shareCodexProjects); the caller knows the app is closed:
// the agent package between its quit and its open.
func CodexAppClosed() {
	n, err := shareCodexProjects(codexHome(), codexProjectAuths(), codexProjectsRecordPath())
	switch {
	case err != nil:
		log.Printf("codex: sharing the Codex app's projects between its accounts: %v", err)
	case n > 0:
		log.Printf("codex: shared the Codex app's projects with %d of Codex's accounts", n)
	}
	codex.Projects.Lock()
	codex.Projects.Last = codexProjectsMark()
	codex.Projects.Unlock()
}

// codexProjectsMark names the state file and the logins as they are now.
func codexProjectsMark() string {
	var b strings.Builder
	for _, p := range []string{codex.GlobalStatePath(codexHome()), codexAuthPath(), loginsPath()} {
		if fi, err := os.Stat(p); err == nil {
			b.WriteString(fi.ModTime().Format(time.RFC3339Nano))
			b.WriteByte('/')
			b.WriteString(fi.Name())
			b.WriteByte(' ')
		}
		b.WriteByte(';')
	}
	return b.String()
}

// codexProjectsStep is codexAppStep's carry: once the state file or the
// logins changed, and only while the Codex app is closed.
func codexProjectsStep(ctx context.Context) {
	codex.Projects.Lock()
	mark := codexProjectsMark()
	skip := mark == codex.Projects.Last || time.Since(codex.Projects.Tried) < codex.ProjectsEvery
	if !skip {
		codex.Projects.Tried = time.Now()
	}
	codex.Projects.Unlock()
	if skip {
		return
	}
	if open, known := codex.AppOpenNow(ctx); !known || open {
		if open {
			codexProjectsLook(codexHome())
		}
		return // carried once it is closed: what it has open it writes over
	}
	codex.ProjectsClosed()
	CodexAppClosed()
}

// codexProjectsShort says whether the Codex app, open, shows fewer
// projects than its identities have together: the folders of the owner's
// local projects (the identity the app is on, whose list is the file's
// own) against those parked under the other identities. owner is that
// identity's key; ok is false when the file isn't the shape magpie knows
// or has no per-identity state.
//
// The answer is the file's bytes' alone, so it is kept with a hash of
// them: while the app is open it is asked every 30 seconds, and each look
// read and parsed the whole state (1.9 MB on the owner's Mac, unchanged
// for weeks), 1.5 GB of a live magpie's 111 GB in 10 hours. The hash is
// read through a pooled buffer, so an unchanged file costs a read and
// nothing kept.
func codexProjectsShort(home string) (owner string, short, ok bool) {
	path := codex.GlobalStatePath(home)
	n, sum, err := fileSum(path)
	if err != nil {
		return "", false, false
	}
	m := &codex.ProjectsSeen
	m.Lock()
	if m.Known && m.Path == path && m.N == n && m.Sum == sum {
		owner, short, ok = m.Owner, m.Short, m.Ok
		m.Unlock()
		return owner, short, ok
	}
	m.Unlock()
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", false, false // not kept: a read that failed is tried again
	}
	owner, short, ok = codex.ProjectsShortOf(raw)
	m.Lock()
	m.Known, m.Path, m.N, m.Sum = true, path, int64(len(raw)), maphash.Bytes(codex.FileSumSeed, raw)
	m.Owner, m.Short, m.Ok = owner, short, ok
	m.Unlock()
	return owner, short, ok
}

// fileSum is the length of the file at path and a maphash of its bytes,
// read a piece at a time.
func fileSum(path string) (int64, uint64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	buf := pieceBuf.Get().(*[32 << 10]byte)
	defer pieceBuf.Put(buf)
	var h maphash.Hash
	h.SetSeed(codex.FileSumSeed)
	n, err := io.CopyBuffer(&h, struct{ io.Reader }{f}, buf[:])
	return n, h.Sum64(), err
}

// codexProjectsLook is one look at the open app's file, from the loop.
func codexProjectsLook(home string) {
	owner, short, ok := codexProjectsShort(home)
	codex.ProjectsHint.Lock()
	defer codex.ProjectsHint.Unlock()
	h := &codex.ProjectsHint
	switch {
	case !ok:
		return
	case h.Owner != "" && owner != h.Owner:
		h.Short, h.Hushed = short, false // the app changed account
	case !short:
		h.Short = false
	}
	h.Owner = owner
}
