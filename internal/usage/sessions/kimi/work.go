package kimi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/edit"
	"github.com/yetone/magpie/internal/platform/filememo"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// WorkShares are the share folders Kimi's Work may keep sessions in,
// each once.
func WorkShares() []string {
	home, _ := os.UserHomeDir()
	return WorkSharesIn(home, runtime.GOOS)
}

func WorkSharesIn(home, goos string) []string {
	var out []string
	add := func(d string) {
		if d == "" {
			return
		}
		d = filepath.Clean(d)
		for _, x := range out {
			if x == d {
				return
			}
		}
		out = append(out, d)
	}
	if ud := DesktopUserData(home, goos); ud != "" {
		var s struct {
			ShareDir string `json:"shareDir"`
		}
		if b, err := os.ReadFile(filepath.Join(ud, "daimon-storage.json")); err == nil && json.Unmarshal(b, &s) == nil && filepath.IsAbs(s.ShareDir) {
			add(s.ShareDir)
		}
		add(filepath.Join(ud, "daimon-share"))
	}
	add(filepath.Join(home, ".kimi"))
	return out
}

// DesktopUserData is the Kimi desktop app's Electron userData.
func DesktopUserData(home, goos string) string {
	switch goos {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "kimi-desktop")
	case "windows":
		base := appdir.Getenv("APPDATA")
		if base == "" {
			base = filepath.Join(home, "AppData", "Roaming")
		}
		return filepath.Join(base, "kimi-desktop")
	default:
		base := appdir.Getenv("XDG_CONFIG_HOME")
		if base == "" {
			base = filepath.Join(home, ".config")
		}
		return filepath.Join(base, "kimi-desktop")
	}
}

// WorkRuntime is the Kimi Code runtime folder of a share.
func WorkRuntime(share string) string {
	return filepath.Join(share, "daimon", "runtime", "kimi-code")
}

// WorkRoot is the runtime folder of a Work session's wire file
// (<root>/home/sessions/<slug>/<id>/agents/<agent>/wire.jsonl), or "" for
// a Kimi Code session of its own.
func WorkRoot(path string) string {
	d := path
	for range 5 {
		d = filepath.Dir(d)
	}
	if filepath.Base(d) != "sessions" || filepath.Base(filepath.Dir(d)) != "home" {
		return ""
	}
	root := filepath.Dir(filepath.Dir(d))
	if filepath.Base(root) != "kimi-code" || filepath.Base(filepath.Dir(root)) != "runtime" ||
		filepath.Base(filepath.Dir(filepath.Dir(root))) != "daimon" {
		return ""
	}
	return root
}

// workModel is one alias of Daimon's config.toml.
type workModel struct {
	Model   string
	Gateway bool // its provider's base_url is on this computer
}

// WorkModels are the aliases of a runtime's config.toml, read again
// only when it changes. What it gives is shared and must not be changed.
func WorkModels(root string) map[string]workModel {
	m, _ := filememo.Read("sessions kimi work config", filepath.Join(root, "config.toml"), func(b []byte) (map[string]workModel, error) {
		var c struct {
			Providers map[string]struct {
				BaseURL string `toml:"base_url"`
			} `toml:"providers"`
			Models map[string]struct {
				Provider string `toml:"provider"`
				Model    string `toml:"model"`
			} `toml:"models"`
		}
		if err := edit.UnmarshalTOML(b, &c); err != nil {
			return nil, err
		}
		out := map[string]workModel{}
		for alias, t := range c.Models {
			out[alias] = workModel{Model: t.Model, Gateway: store.LoopbackURL(c.Providers[t.Provider].BaseURL)}
		}
		return out, nil
	})
	return m
}
