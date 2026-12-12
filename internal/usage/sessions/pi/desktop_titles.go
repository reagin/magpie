package pi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/platform/appdir"
)

// DesktopDir is where PI-Desktop keeps its data (DesktopDataIn for
// this user's folders), "" where that can't be told.
func DesktopDir() string {
	home, _ := os.UserHomeDir()
	d, _ := DesktopDataIn(runtime.GOOS, home, DesktopAppData(runtime.GOOS, home))
	return d
}

// DesktopDataIn is PI-Desktop's data folder, where pi.sqlite and its
// secrets are, on the system goos for the home folder home and Electron's
// app data folder appData (its resolveDataDir and storage/preferences.ts,
// v0.23.0): $PI_DESKTOP_DATA_DIR when set, else the data root
// storage-location.json in its userData (appData/PI-Desktop) names, which
// Settings › Storage moves it to, else ~/.pi-desktop. A relative
// $PI_DESKTOP_DATA_DIR is resolved from PI-Desktop's own working folder,
// and a storage-location.json that can't be read or isn't one PI-Desktop
// takes stops it starting, so both are errors: the folder isn't known.
func DesktopDataIn(goos, home, appData string) (string, error) {
	// as set: magpie's own reading passes a relative one over
	env := appdir.Getenv("PI_DESKTOP_DATA_DIR")
	if env == "" {
		env = os.Getenv("PI_DESKTOP_DATA_DIR")
	}
	if d := strings.TrimSpace(env); d != "" {
		if !filepath.IsAbs(d) {
			return "", fmt.Errorf("PI_DESKTOP_DATA_DIR is a relative folder (%s), which PI-Desktop resolves from where it was started", d)
		}
		return filepath.Clean(d), nil
	}
	def := filepath.Join(home, ".pi-desktop")
	if appData == "" {
		return def, nil
	}
	p := filepath.Join(appData, "PI-Desktop", "storage-location.json")
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return def, nil
	} else if err != nil {
		return "", err
	}
	var pref struct {
		Version int `json:"version"`
		Roots   *struct {
			Data string `json:"data"`
		} `json:"roots"`
	}
	if err := json.Unmarshal(b, &pref); err != nil || pref.Version != 1 || pref.Roots == nil || !desktopAbs(goos, pref.Roots.Data) {
		return "", fmt.Errorf("%s isn't a storage location PI-Desktop reads", p)
	}
	return pref.Roots.Data, nil
}

// desktopAbs says p is an absolute path on goos, as Node's isAbsolute
// there has it.
func desktopAbs(goos, p string) bool {
	if goos == "windows" {
		return len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') || strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//")
	}
	return strings.HasPrefix(p, "/")
}

// DesktopAppData is Electron's appData folder on goos, the one
// PI-Desktop's userData is in.
func DesktopAppData(goos, home string) string {
	switch goos {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support")
	case "windows":
		if d := appdir.Getenv("APPDATA"); d != "" {
			return d
		}
		return filepath.Join(home, "AppData", "Roaming")
	}
	if d := appdir.Getenv("XDG_CONFIG_HOME"); d != "" {
		return d
	}
	return filepath.Join(home, ".config")
}

var DesktopTitles struct {
	sync.Mutex
	At    time.Time
	Stamp string            // pi.sqlite's and its log's size and time when read
	Names map[string]string // session id → its title
}

// DesktopTitlesHeld is how long the names read stand before the
// database is looked at again. Tests set it to 0.
var DesktopTitlesHeld = time.Second

// ForgetDesktopTitles lets the names read go: a new start (Reset) reads
// them again.
func ForgetDesktopTitles() {
	DesktopTitles.Lock()
	DesktopTitles.Names, DesktopTitles.Stamp, DesktopTitles.At = nil, "", time.Time{}
	DesktopTitles.Unlock()
}

// IsDesktop says whether a gateway session's agent may be PI-Desktop's:
// its own name, or Pi's, which it goes by unless given a User-Agent of
// its own (#1966).
func IsDesktop(agent string) bool { return agent == "pi-desktop" || agent == "pi" }
