package gateway

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/store"

	"github.com/yetone/magpie/internal/platform/lastgood"
	"github.com/yetone/magpie/internal/settings"
)

// Trash is the trash folder (and key prefix) of deleted gateway
// sessions; no agent has this id.
const Trash = "gateway"

var HiddenMu sync.Mutex

func HiddenPath() string { return filepath.Join(settings.Dir(), "gateway-sessions-hidden.json") }

type HiddenGateway struct {
	Agent string    `json:"agent"`
	ID    string    `json:"id"`
	Last  time.Time `json:"last"`
}

func ReadHidden() []HiddenGateway {
	var out []HiddenGateway
	b, err := os.ReadFile(HiddenPath())
	if err == nil {
		json.Unmarshal(b, &out)
	}
	return out
}

func WriteHidden(list []HiddenGateway) error {
	if err := keepUnreadHidden(); err != nil {
		return err
	}
	if len(list) == 0 {
		if err := os.Remove(HiddenPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	b, err := json.Marshal(list)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(settings.Dir(), 0o700); err != nil {
		return err
	}
	tmp := HiddenPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, HiddenPath())
}

// keepUnreadHidden copies a gateway-sessions-hidden.json that doesn't parse
// aside before it is written over (or taken away): it holds the deletions
// magpie made before, and a read that came back empty is unknown, not
// nothing. A copy that can't be made stops the write.
func keepUnreadHidden() error {
	return lastgood.KeepUnparsed(HiddenPath(), lastgood.Into[[]HiddenGateway])
}

// Hidden says whether a gateway session was deleted: true when it
// was, and had no request after its last one then.
func Hidden() func(agent, id string, last time.Time) bool {
	HiddenMu.Lock()
	list := ReadHidden()
	HiddenMu.Unlock()
	return HiddenIn(list)
}

// HiddenIn is Hidden over list, a read of the hidden list.
func HiddenIn(list []HiddenGateway) func(agent, id string, last time.Time) bool {
	m := map[string]time.Time{}
	for _, h := range list {
		m[h.Agent+"|"+h.ID] = h.Last
	}
	return func(agent, id string, last time.Time) bool {
		at, ok := m[agent+"|"+id]
		return ok && !last.After(at)
	}
}

// Sizes is what conversation text magpie keeps of each gateway
// session, in bytes, read in one walk of the store.
func Sizes() func(agent, id string) int64 {
	by := map[string]int64{}
	Mu.Lock()
	root := Dir()
	Mu.Unlock()
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			by[filepath.Base(filepath.Dir(p))] += fi.Size()
		}
		return nil
	})
	return func(agent, id string) int64 { return by[Identity(agent, id)] }
}

// Hide hides the gateway sessions keys name ("<agent>|<id>", as
// GatewayKeys gives them) up to at, for a native session Delete moved to
// the trash: with its files gone, the gateway's record of the same session
// was listed as one seen only through the gateway. It gives what it wrote,
// for Restore to take out (Unhide).
func Hide(keys []string, at time.Time) ([]HiddenGateway, error) {
	var add []HiddenGateway
	seen := map[string]bool{}
	for _, k := range keys {
		agent, id, ok := strings.Cut(k, "|")
		if !ok || agent == "" || id == "" || seen[k] {
			continue
		}
		seen[k] = true
		add = append(add, HiddenGateway{Agent: agent, ID: id, Last: at})
	}
	if len(add) == 0 {
		return nil, nil
	}
	HiddenMu.Lock()
	defer HiddenMu.Unlock()
	list := ReadHidden()
	kept := list[:0]
	for _, h := range list {
		if !seen[h.Agent+"|"+h.ID] {
			kept = append(kept, h)
		}
	}
	if err := WriteHidden(append(kept, add...)); err != nil {
		return nil, err
	}
	return add, nil
}

// Unhide takes the entries Hide wrote out of the hidden list,
// those not written over since.
func Unhide(hid []HiddenGateway) error {
	if len(hid) == 0 {
		return nil
	}
	mine := map[string]time.Time{}
	for _, h := range hid {
		mine[h.Agent+"|"+h.ID] = h.Last
	}
	HiddenMu.Lock()
	defer HiddenMu.Unlock()
	list := ReadHidden()
	kept := list[:0]
	for _, h := range list {
		if at, ok := mine[h.Agent+"|"+h.ID]; !ok || !at.Equal(h.Last) {
			kept = append(kept, h)
		}
	}
	if len(kept) == len(list) {
		return nil
	}
	return WriteHidden(kept)
}

func IsKey(key string) bool { return strings.HasPrefix(key, Trash+"/") }

// TrashFiles are the trashed gateway text folders, each with the
// date it was recorded on ("" when its name isn't one).
func TrashFiles() (paths, dates []string) {
	paths, _ = filepath.Glob(filepath.Join(store.TrashDir(), Trash, "*", "files", "*"))
	for _, p := range paths {
		d := filepath.Base(p)
		if _, err := time.Parse(time.DateOnly, d); err != nil {
			d = ""
		}
		dates = append(dates, d)
	}
	return paths, dates
}

// clearTrash erases the text of deleted gateway sessions, all of it,
// or (expired) what is past the recording's retention. Called under
// gateway.Mu. The trash notes are kept, so Restore still lists the session
// again.
func clearTrash(expired func(date string) bool) error {
	paths, dates := TrashFiles()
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
