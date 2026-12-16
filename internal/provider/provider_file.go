package provider

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/filememo"
	"github.com/yetone/magpie/internal/platform/lastgood"
	"github.com/yetone/magpie/internal/platform/steady"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// Path is the file the user's providers live in.
func Path() string { return appdir.Join(appdir.Config(), "providers.json") }

// load is the file for a read that goes on without it: start-up, the
// gateway, the catalog. One that can't be read is taken as empty there;
// what lists the providers to the user says so (FileError), and an edit
// refuses (read).
func load() file {
	f, _ := read()
	return f
}

// storedFile is load for a read that changes nothing, parsed once until the
// file changes: the gateway asked for one provider's proxy (storedPicks)
// and whether it is left alone (leftAlone) for each request and each
// background look, each a parse of the whole file, 3.6 GB of a live
// magpie's 33 GB in 53 minutes. What it returns is shared: the caller
// must not change it, nor a list or map in it.
func storedFile() file {
	f, err := filememo.Read("providers", Path(), parseProviders)
	if err != nil {
		// missing, or a file that doesn't decode: read's own way, its
		// last good generation
		return load()
	}
	return f
}

func parseProviders(b []byte) (file, error) {
	var f file
	err := json.Unmarshal(bytes.TrimPrefix(b, utf8BOM), &f)
	return f, err
}

// ErrUnreadable is a providers.json that is there but can't be read or
// decoded: never an empty catalog, to list as none, back up or write over.
var ErrUnreadable = errors.New("providers.json can't be read")

type unreadableError struct {
	path string
	err  error
}

func (e *unreadableError) Error() string {
	return fmt.Sprintf("%s can't be read (%v); magpie left it unchanged — fix it or move it aside", e.path, e.err)
}

func (e *unreadableError) Unwrap() []error { return []error{ErrUnreadable, e.err} }

// Reads used for an edit must keep errors: a broken file is not an empty
// catalog to write over. Only a missing file is a first use.
// fileReads counts read, for the test that a page's look at whether the
// file parses doesn't parse it again.
var fileReads atomic.Int64

func read() (file, error) {
	fileReads.Add(1)
	var f file
	b, err := steady.ReadFile(Path())
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, &unreadableError{Path(), err}
	}
	// An editor that saves with a byte-order mark leaves JSON that Go's
	// decoder refuses; read as broken, the file fell back to its .bak, an
	// older generation without what was saved since (#1821).
	b = bytes.TrimPrefix(b, utf8BOM)
	if err := json.Unmarshal(b, &f); err != nil {
		// one left all zero by a crash (#1505) is its last good generation
		bak, ferr := lastgood.Fallback(Path(), b, validProviders)
		if ferr != nil {
			return file{}, &unreadableError{Path(), err}
		}
		f = file{}
		if err := json.Unmarshal(bak, &f); err != nil {
			return file{}, &unreadableError{Path(), err}
		}
	}
	f.SearchesSet = f.SearchesSet || len(f.Searches) > 0
	return f, nil
}

// validProviders is providers.json's contents read as the catalog.
func validProviders(b []byte) bool {
	var f file
	return json.Unmarshal(bytes.TrimPrefix(b, utf8BOM), &f) == nil
}

var utf8BOM = []byte("\xef\xbb\xbf")

// FileError is why providers.json can't be read, nil when it can or isn't
// there: for what lists the providers to say so, not "none yet".
func FileError() error {
	// a file that parses, parsed once until it changes (storedFile): each
	// Providers page parsed the whole of it again only to see it does
	if _, err := filememo.Read("providers", Path(), parseProviders); err == nil {
		return nil
	}
	_, err := read()
	return err
}

// Routings is the routing of each provider and group providers.json sets
// one for, read from the file alone: for what asks often (the rotation
// plugin's InUse), without building the catalog and reading every sign-in.
func Routings() ([]string, error) {
	f, err := read()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range f.Providers {
		if p.Routing != "" {
			out = append(out, p.Routing)
		}
	}
	for _, g := range f.Groups {
		if g.Routing != "" {
			out = append(out, g.Routing)
		}
	}
	return out, nil
}

// store replaces providers.json whole, through a file renamed over it, so
// that a read at that moment sees the old catalog or the new one, never a
// file cut short.
func store(f file) error {
	p := Path()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	// a group as it was read has the models its patterns matched then
	// among its members: they are found again each time, never written
	f.Groups = slices.Clone(f.Groups)
	for i := range f.Groups {
		f.Groups[i] = f.Groups[i].stored()
	}
	f.SearchesSet = f.SearchesSet || len(f.Searches) > 0
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	// a file edited by hand that doesn't parse is the user's, left as it
	// is: read gave its last good generation, and writing that with this
	// change over it lost the edit (sarosaka1023 on X)
	if err := lastgood.KeepEdited(p, validProviders, 0o600); err != nil {
		if e := (*lastgood.EditedError)(nil); errors.As(err, &e) {
			return &unreadableError{p, errors.New(e.Why)}
		}
		return err
	}
	// what each group was before this write, for its history
	histMu.Lock()
	was, known := storedGroups()
	if err := writeStored(p, append(b, '\n')); err != nil {
		histMu.Unlock()
		return err
	}
	if known {
		recordGroups(was, f.Groups)
	}
	histMu.Unlock()
	pruneIcons(f)
	// what agents were handed of the catalog may be out of date now
	catalog.Touched()
	// and a request waiting to ask a provider again asks it as saved now
	editedNow()
	return nil
}
