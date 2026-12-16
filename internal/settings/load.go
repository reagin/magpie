package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/filememo"
	"github.com/yetone/magpie/internal/platform/lastgood"
)

// Path is the settings file.
func Path() string { return appdir.Join(Dir(), "settings.json") }

// Dir is the folder every magpie file lives in: the data folder beside a
// portable magpie (appdir.Portable), else ~/.config/magpie.
func Dir() string { return appdir.Config() }

// Portable is the data folder of a portable magpie, or "" when installed.
func Portable() string { return appdir.Portable() }

// Serialize reads with saves too: the editor preserves hard links by
// writing them in place rather than replacing their inode.
var fileMu sync.RWMutex

// writing is set while fileMu is held for a write: what a write is made
// from is read from the disk even while a request holds what was read
// (filememo.Hold), or a change another magpie or the user made in the
// held second would be written over. Only set or read under fileMu.
var writing bool

// lockFile takes fileMu for a write, and returns what lets it go.
func lockFile() (unlock func()) {
	fileMu.Lock()
	writing = true
	return func() {
		writing = false
		fileMu.Unlock()
	}
}

// Load reads the settings; anything missing or unreadable is the default.
func Load() Settings {
	fileMu.RLock()
	defer fileMu.RUnlock()
	return load()
}

// LoadChecked is Load, and an error when what the file holds is unknown:
// it is there but can't be read, or it doesn't parse and has no last good
// generation to read instead. The Settings returned then are Load's (the
// defaults), which a caller guarding something with a setting (the
// gateway's allow list) must not take for the user's own: a failed read
// is unknown, never empty. No file, or an empty one, is no settings and
// not an error — the cases Save writes over, where it refuses the others.
func LoadChecked() (Settings, error) {
	fileMu.RLock()
	defer fileMu.RUnlock()
	return loadChecked()
}

// Shared is Load without a copy of its own: the settings every caller of
// Shared is given for the same settings.json, for a look made on each
// gateway request (redaction, wires, efforts, images). Only for reading:
// a caller never writes into its maps or slices (append reallocates, as
// each slice is held at its length), and one that changes anything takes
// Load's copy instead. Unreadable, it is Load's defaults as they are.
var defaultSharedBase = sync.OnceValue(func() struct {
	s       Settings
	hasRefs bool
} {
	s := Settings{DockSettled: true, VideoGenOwn: true}.normal()
	return struct {
		s       Settings
		hasRefs bool
	}{s: s, hasRefs: s.hasNonNilRefs()}
})

func defaultSettings() Settings {
	s := defaultSharedBase().s
	s.TextSize = DefaultTextSize()
	return s
}

func defaultSettingsOwned() Settings {
	d := defaultSharedBase()
	s := d.s
	s.TextSize = DefaultTextSize()
	if d.hasRefs {
		return s.clone()
	}
	return s
}

func Shared() Settings {
	fileMu.RLock()
	defer fileMu.RUnlock()
	b, err := filememo.Read("settings", pathNow(), func(b []byte) ([]byte, error) { return b, nil })
	if err != nil {
		if os.IsNotExist(err) {
			return defaultSettings()
		}
		return load()
	}
	if s, ok := sharedFor(b); ok {
		return s
	}
	s, err := parse(b)
	if err != nil {
		return s
	}
	if s, ok := sharedFor(b); ok {
		return s
	}
	return s
}

// SharedChecked is Shared with LoadChecked's error: the settings without
// a copy of their own while settings.json parses whole, and LoadChecked's
// copy (or its error) otherwise. Read only, as Shared is: the gateway's
// allow list asks on every request the GUI and gateway serve, and a copy
// each time was most of what a state poll's Settings cost.
func SharedChecked() (Settings, error) {
	fileMu.RLock()
	defer fileMu.RUnlock()
	if !writing {
		if b, err := filememo.Read("settings", pathNow(), func(b []byte) ([]byte, error) { return b, nil }); err == nil {
			if s, ok := sharedFor(b); ok {
				return s, nil
			}
		} else if os.IsNotExist(err) {
			return defaultSettings(), nil
		}
	}
	return loadChecked()
}

// SharedModelIDs is Shared().ModelIDs, read for each model a list is
// built of: only that field is parsed, once per change of the file, and a
// missing file has none without the defaults Shared builds each time.
// Unreadable or unparsable, it is what Shared says. It is shared: the
// caller must not change it.
func SharedModelIDs() map[string]string {
	fileMu.RLock()
	ids, err := filememo.Read("settings-model-ids", pathNow(), func(b []byte) (map[string]string, error) {
		var s struct {
			ModelIDs map[string]string `json:"modelIDs"`
		}
		err := json.Unmarshal(b, &s)
		return s.ModelIDs, err
	})
	fileMu.RUnlock()
	if err == nil {
		return ids
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return Shared().ModelIDs
}

// pathNow is Path, built again only when what it is built from changed:
// SharedModelIDs is read several times for each list, and Path's joins
// were most of what building one allocated.
func pathNow() string {
	k := pathFrom{appdir.Portable(), os.Getenv("XDG_CONFIG_HOME"), os.Getenv("HOME"), os.Getenv("USERPROFILE")}
	if m := lastPath.Load(); m != nil && m.from == k {
		return m.path
	}
	path := Path()
	lastPath.Store(&pathMemo{k, path})
	return path
}

type pathFrom struct{ portable, xdg, home, profile string }

type pathMemo struct {
	from pathFrom
	path string
}

var lastPath atomic.Pointer[pathMemo]

// sharedFor is the shared Settings parse keeps for contents b, when it
// keeps them.
func sharedFor(b []byte) (Settings, bool) {
	parsed.Lock()
	defer parsed.Unlock()
	if parsed.raw == nil || !bytes.Equal(parsed.raw, b) {
		return Settings{}, false
	}
	if !parsed.normed {
		parsed.norm, parsed.normed = parsed.s.clone().normal().clone(), true
	}
	return parsed.norm, true
}

// load is called with fileMu held for reading or writing.
func load() Settings {
	s, _ := loadChecked()
	return s
}

// loadChecked is LoadChecked, called with fileMu held.
func loadChecked() (Settings, error) {
	var s Settings
	// read again only once the file changed: a look at the agents asks for
	// the settings for every model of every agent (hundreds of reads, a
	// fifth of the Agents page's wait)
	through := filememo.Read[[]byte]
	if writing {
		through = filememo.ReadNow[[]byte]
	}
	path := pathNow()
	b, err := through("settings", path, func(b []byte) ([]byte, error) { return b, nil })
	if err != nil {
		if os.IsNotExist(err) {
			// a new install: With window is its default
			return defaultSettingsOwned(), nil
		}
		return s.settleDock().settleVideo().normal(), fmt.Errorf("could not read settings at %s: %w", Path(), err)
	}
	return parse(b)
}

// Defaults are the settings of a new install, with no settings.json:
// what `magpie settings list` shows as each one's default, and what
// `magpie settings reset` puts back.
func Defaults() Settings {
	return Settings{DockSettled: true, VideoGenOwn: true}.normal()
}

// settleVideo reads a VideoGen written before it had its own "off"
// (VideoGenOwn unset) as that magpie did: with image generation off, an
// empty one is off.
func (s Settings) settleVideo() Settings {
	if s.VideoGenOwn {
		return s
	}
	if s.ImageGen == "off" && s.VideoGen == "" {
		s.VideoGen = "off"
	}
	s.VideoGenOwn = true
	return s
}

// settleDock reads a Dock choice written before With window was the
// default (DockSettled unset) as that magpie did: no choice is Hide.
func (s Settings) settleDock() Settings {
	if s.DockSettled {
		return s
	}
	if !s.Dock && !s.DockWindow && !s.DockNever {
		s.DockNever = true
	}
	s.DockSettled = true
	return s
}

// parsed is the last settings.json that parsed whole and what it read as,
// before normal (s), and after it for Shared (norm, once asked): a
// gateway request asks for the settings a dozen times over, and parsing
// the file each time was most of what a request allocated. Keyed on the
// bytes themselves, so only the same contents read as the same settings.
var parsed struct {
	sync.Mutex
	raw    []byte
	s      Settings
	norm   Settings
	normed bool
}

// Parse is settings.json's contents b read as Load reads them, for a
// caller that decides by one read of the file it has checked itself.
func Parse(b []byte) (Settings, error) { return parse(b) }

// parse is settings.json's contents b read as Settings, from its last good
// generation when b doesn't parse. Each call has a Settings of its own to
// change: the one kept for the same bytes is cloned, never handed out.
func parse(b []byte) (Settings, error) {
	parsed.Lock()
	if parsed.raw != nil && bytes.Equal(parsed.raw, b) {
		s := parsed.s
		parsed.Unlock()
		return s.clone().normal(), nil
	}
	parsed.Unlock()
	var s Settings
	var err error
	parses.Add(1)
	perr := json.Unmarshal(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")), &s)
	if perr == nil {
		s = s.settleDock().settleVideo()
		// only what parsed whole is kept: a last good generation read in
		// its place is read again, as is a file that can't be read at all
		parsed.Lock()
		parsed.raw, parsed.s, parsed.norm, parsed.normed = bytes.Clone(b), s, Settings{}, false
		parsed.Unlock()
		return s.clone().normal(), nil
	}
	// one left all zero by a crash (#1505) is its last good generation
	bak, ferr := lastgood.Fallback(Path(), b, validSettings)
	if ferr == nil {
		s = Settings{}
		_ = json.Unmarshal(bytes.TrimPrefix(bak, []byte("\xef\xbb\xbf")), &s)
	} else if len(bytes.TrimSpace(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")))) != 0 {
		err = fmt.Errorf("could not read settings at %s: %w", Path(), perr)
	}
	return s.settleDock().settleVideo().normal(), err
}

// parses counts settings.json's parses (Parses).
var parses atomic.Int64

// Parses is how many times settings.json has been parsed in this process,
// for a test that a look holding the settings doesn't read them again for
// each thing it looks at.
func Parses() int64 { return parses.Load() }

// validSettings is settings.json's contents read as Settings.
func validSettings(b []byte) bool {
	var s Settings
	return json.Unmarshal(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")), &s) == nil
}
