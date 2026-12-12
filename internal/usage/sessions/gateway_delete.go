package sessions

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/gateway"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// Deleting a gateway session (lc on Discord: a Claude Code session seen only
// through magpie's gateway was listed "read only"). Such a session has no
// file of the agent's on this computer, so what magpie can delete is what it
// keeps of it: its row in the session lists, and the conversation text it
// recorded, if any. The text is moved into magpie's trash like a native
// session's files, under trash/sessions/gateway/, and the row is hidden up
// to the last request it had; Restore moves the text back and shows the row
// again. The usage ledger is never touched, so Usage's totals stay as they
// were, and a request under the same session after the delete lists it
// again. Trashed text still expires as the recording does
// (GatewayKeepDays), and clearing the recorded conversations clears it too:
// the recording promises that much.

// DeleteGateway deletes a gateway session as described above: last is its
// last request as listed. One that had a request in the last minute may
// still be going on, and is left (ErrActive).
func DeleteGateway(agent, id string, title string, last time.Time) (Trashed, error) {
	if agent == "" || id == "" {
		return Trashed{}, errors.New("no such session")
	}
	now := time.Now()
	if now.Sub(last) < store.ActiveWindow {
		return Trashed{}, store.ErrActive
	}
	gateway.Mu.Lock()
	defer gateway.Mu.Unlock()
	hash := gateway.Identity(agent, id)
	buckets, _ := filepath.Glob(filepath.Join(gateway.Dir(), "*", hash))
	t := Trashed{Agent: agent, ID: id, Title: title, Last: last, Deleted: now, Gateway: true, Items: []moved{}}
	name := now.UTC().Format("20060102T150405.000000000") + "-" + hash[:16]
	dir := filepath.Join(store.TrashDir(), gateway.Trash, name)
	t.Key = gateway.Trash + "/" + name
	if err := os.MkdirAll(filepath.Join(dir, "files"), 0o700); err != nil {
		return Trashed{}, err
	}
	for _, p := range buckets {
		// named by its date, which its expiry is read from
		m := moved{From: p, Name: filepath.Base(filepath.Dir(p))}
		t.Size += sizeOf(p)
		if err := move(p, filepath.Join(dir, "files", m.Name)); err != nil {
			for _, back := range t.Items {
				move(filepath.Join(dir, "files", back.Name), back.From)
			}
			os.RemoveAll(dir)
			return Trashed{}, err
		}
		t.Items = append(t.Items, m)
		writeManifest(dir, t)
	}
	if err := writeManifest(dir, t); err != nil {
		return Trashed{}, err
	}
	gateway.HiddenMu.Lock()
	defer gateway.HiddenMu.Unlock()
	list := gateway.ReadHidden()
	kept := list[:0]
	for _, h := range list {
		if h.Agent != agent || h.ID != id {
			kept = append(kept, h)
		}
	}
	if err := gateway.WriteHidden(append(kept, gateway.HiddenGateway{Agent: agent, ID: id, Last: last})); err != nil {
		// the text goes back, and the session stays as it was
		for _, back := range t.Items {
			move(filepath.Join(dir, "files", back.Name), back.From)
		}
		os.RemoveAll(dir)
		return Trashed{}, err
	}
	return t, nil
}

// restoreGateway moves a deleted gateway session's text back, what of it
// hasn't expired or been cleared since, and lists the session again.
func restoreGateway(dir string, t Trashed) error {
	gateway.Mu.Lock()
	defer gateway.Mu.Unlock()
	var back []moved
	for _, m := range t.Items {
		if _, err := os.Lstat(filepath.Join(dir, "files", m.Name)); err != nil {
			continue
		}
		if _, err := os.Lstat(m.From); err == nil {
			return errors.New("the session was recorded again that day; nothing was restored")
		}
		back = append(back, m)
	}
	for i, m := range back {
		if err := move(filepath.Join(dir, "files", m.Name), m.From); err != nil {
			for _, b := range back[:i] {
				move(b.From, filepath.Join(dir, "files", b.Name))
			}
			return err
		}
	}
	gateway.HiddenMu.Lock()
	defer gateway.HiddenMu.Unlock()
	list := gateway.ReadHidden()
	kept := list[:0]
	for _, h := range list {
		if h.Agent != t.Agent || h.ID != t.ID {
			kept = append(kept, h)
		}
	}
	return gateway.WriteHidden(kept)
}

// gatewayTrashFiles are the trashed gateway text folders, each with the
// date it was recorded on ("" when its name isn't one).
func gatewayTrashFiles() (paths, dates []string) {
	paths, _ = filepath.Glob(filepath.Join(store.TrashDir(), gateway.Trash, "*", "files", "*"))
	for _, p := range paths {
		d := filepath.Base(p)
		if _, err := time.Parse(time.DateOnly, d); err != nil {
			d = ""
		}
		dates = append(dates, d)
	}
	return paths, dates
}

// clearGatewayTrash erases the text of deleted gateway sessions, all of it,
// or (expired) what is past the recording's retention. Called under
// gateway.Mu. The trash notes are kept, so Restore still lists the session
// again.
func clearGatewayTrash(expired func(date string) bool) error {
	paths, dates := gatewayTrashFiles()
	var errs []error
	for i, p := range paths {
		if expired == nil || (dates[i] != "" && expired(dates[i])) {
			if err := os.RemoveAll(p); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}
