package sessions

import (
	"path/filepath"

	"github.com/yetone/magpie/internal/usage/sessions/kimi"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// Kimi's desktop app's Work (CNSA0422 on X: its calls never reached
// Usage). Read from Kimi 3.2.27's own bundle (com.moonshot.kimichat), whose
// Work agent is Daimon 1.0.10 running the Kimi Code runtime 0.5.1 it
// vendors. The app starts Daimon with KIMI_SHARE_DIR set to its share
// folder: <userData>/daimon-share, or the absolute shareDir the app keeps
// in <userData>/daimon-storage.json when Settings moved it. userData is
// Electron's, kimi-desktop under ~/Library/Application Support on a Mac and
// %APPDATA% on Windows (and ~/.config on Linux). Daimon run on its own,
// without the variable, shares ~/.kimi.
//
// Daimon keeps its state in <share>/daimon and gives Kimi Code its own
// home, <share>/daimon/runtime/kimi-code/home, so a Work session is a Kimi
// Code session there: sessions/<slug>/<id>/agents/<agent>/wire.jsonl with
// the same usage.record lines calls_kimi.go reads. Its calls are counted as
// Kimi Code's ("kimi"), as MiniMax Code Desktop's are as MiniMax Code's.
//
// Two things differ. A record's model is Daimon's alias ("daimon-kimi-code"
// by default), the key of a [models."<alias>"] table in the config.toml
// Daimon writes for the runtime beside home; its model (k2p6-agent on Kimi's
// coding endpoint) is the call's model. And magpie's kimi-desktop
// agent plugin points the alias's provider at a bridge on this computer
// that forwards to the gateway, which logs those calls itself: a call made
// while that config.toml's base_url is a loopback address is the
// gateway's. config.toml is only the current setting, so history read for
// the first time is judged by it.

// kimiWorkCallFiles are the wire files of every Work session.
func kimiWorkCallFiles() []store.File {
	var out []store.File
	for _, s := range kimi.WorkShares() {
		out = append(out, kimiFilesIn(filepath.Join(kimi.WorkRuntime(s), "home", "sessions"))...)
	}
	return out
}
