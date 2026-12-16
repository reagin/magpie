package claude

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/bridge/bridgesid"
	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/lazyre"
)

func ConfigDir() string { return appdir.ClaudeDir() }

// ProjectName is the folder Claude Code keeps a working directory's
// sessions under: the path with everything but letters and digits made "-".
func ProjectName(path string) string {
	return strings.Map(func(r rune) rune {
		if r < 128 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return r
		}
		return '-'
	}, path)
}

// SweepBridgeProjects removes the projects that runs from before
// --no-session-persistence left in Claude Code's folder: only those named
// after a magpie-claude- folder in the temp directory, which no one but the
// bridge works in.
func SweepBridgeProjects(claudeDir, tempDir string) {
	var prefixes []string
	for _, d := range []string{tempDir, EvalSymlinks(tempDir)} {
		prefix := ProjectName(filepath.Join(d, "magpie-claude-"))
		if !slices.Contains(prefixes, prefix) {
			prefixes = append(prefixes, prefix)
		}
	}
	root := filepath.Join(claudeDir, "projects")
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		for _, prefix := range prefixes {
			rest, ok := strings.CutPrefix(e.Name(), prefix)
			if ok && e.IsDir() && rest != "" && strings.Trim(rest, "0123456789") == "" {
				_ = os.RemoveAll(filepath.Join(root, e.Name()))
				break
			}
		}
	}
}

// SweepBridgeTemps removes the folders runs a gateway no longer running
// left in the temp directory: a run's own magpie-claude-<n> (its tools.json,
// its work folder when it has no shared one) is removed when it ends, but a
// gateway quit for an update, or killed, ends none of its runs (#958).
// Another gateway on the same account (a dev build) makes them in the same
// folder, so only those untouched for as long as a session's passing files
// are left (TempLongest) go: a run's helper reads its tools.json as it
// starts, and a run working in its folder touches it.
func SweepBridgeTemps(tempDir string) {
	entries, _ := os.ReadDir(tempDir)
	for _, e := range entries {
		rest, ok := strings.CutPrefix(e.Name(), "magpie-claude-")
		if !ok || !e.IsDir() || rest == "" || strings.Trim(rest, "0123456789") != "" {
			continue
		}
		if path := filepath.Join(tempDir, e.Name()); untouchedFor(path, TempLongest) {
			_ = os.RemoveAll(path)
		}
	}
}

// WorkDir is the folder every run works in. Claude Code tells its
// model the working directory in its system prompt, after its own fixed
// part and before the conversation: a folder of its own for each run made
// every prompt new to Anthropic's cache from there on, a caller's system
// prompt and its history written again each time, with only Claude Code's
// own part (some 2.8k tokens) read.
//
// It is in the temp folder, which is in no git repository: Claude Code puts
// the status and recent commits of the repository its folder is in into
// the prompt, so a folder under a home kept in git (dotfiles) would send
// them with every request, and break the cache whenever they change. The
// folder is the user's own (WorkName: their uid in its name where
// the temp folder is shared, as /tmp is on Linux), and used only when it
// is a folder they own that no one else can write to: one someone else
// made, or could put a CLAUDE.md in, would be read by every run.
func WorkDir() (string, error) {
	dir := filepath.Join(os.TempDir(), WorkName())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	fi, err := os.Lstat(dir)
	switch {
	case err != nil:
		return "", err
	case !fi.IsDir():
		return "", fmt.Errorf("%s is not a folder", dir)
	case othersCanWrite(fi):
		return "", fmt.Errorf("%s can be written by others (%v)", dir, fi.Mode().Perm())
	case !ownedByMe(fi):
		return "", fmt.Errorf("%s belongs to another user", dir)
	}
	return dir, nil
}

// EnvReminder is the environment a client Claude Code gives in a
// user turn, as a text of its own: "<system-reminder>\n# Environment\nYou
// have been invoked in the following environment: \n - Primary working
// directory: /x …</system-reminder>" (2.1.336 to a server it sends no
// {role: "system"} message, captured), or "# Environment update" when its
// folder moved. Unread, a Claude Code client on this computer had its run
// work in magpie's own folder and told nothing more, its model given two
// working directories, the client's and the run's, and a client on
// another computer was told the environment "given elsewhere" is not its
// tools', which both were (kitty123152 on X). Only a whole text that is
// Claude Code's reminder of its environment is read: a line a user quotes
// is still no caller's word.
func EnvReminder(text string) (string, bool) {
	t := strings.TrimSpace(text)
	body, ok := strings.CutPrefix(t, "<system-reminder>")
	if !ok || !strings.HasSuffix(body, "</system-reminder>") {
		return "", false
	}
	body = strings.TrimSpace(strings.TrimSuffix(body, "</system-reminder>"))
	if !strings.HasPrefix(body, "# Environment\n") && !strings.HasPrefix(body, "# Environment update\n") {
		return "", false
	}
	return body, true
}

// ClientSaidWorkDir is where the caller itself says its working directory
// is, on a line of its own: Claude Code's, in its instructions (" - Primary
// working directory: /x", a moved folder as "Primary working directory: /y
// (was /x)"), on a --bare run just "CWD: /x"; OpenCode's, in its <env>;
// pi's ("Current working directory:"); Codex's <cwd> on its line, and
// pi 1.x's, whose <cwd> holds the folder on a line of its own
// ("<cwd>\n/x\n</cwd>"): read only on one line, pi's runs started in
// magpie's temp folder and its model was told both (fysly on X). The
// path's &, < and > come as entities (workDirIn reads them the same way).
var ClientSaidWorkDir = lazyre.New(`(?m)^\s*(?:-\s*)?(?:Primary working directory|Working directory|Current working directory|CWD): *([^\r\n]+)$|<cwd>\s*([^<\r\n]+?)\s*</cwd>`)

// ClientTurnWorkDir is where a caller says its working directory is in a
// turn of the conversation, on a line of its own: Codex's
// <environment_context> is one of the user's, OpenCode's <env> a later
// message. Claude Code states its folder in its instructions or a system
// message of its own, and --bare's "CWD:" is its whole system prompt, so
// their forms are not read in a turn: a line a user message quotes —
// Claude Code's or anyone's — is no caller's word.
var ClientTurnWorkDir = lazyre.New(`(?m)^\s*(?:-\s*)?(?:Working directory|Current working directory): *([^\r\n]+)$|<cwd>\s*([^<\r\n]+?)\s*</cwd>`)

func EvalSymlinks(path string) string {
	if p, err := filepath.EvalSymlinks(path); err == nil {
		return p
	}
	return path
}

// Sessions is the project folders Claude Code saves a session of a
// run in work under: work's own name and, where it is a link (macOS's
// /var), the real path's, in configDir ("" for Claude Code's own).
func Sessions(configDir, work string) []string {
	if configDir == "" {
		configDir = ConfigDir()
	}
	var dirs []string
	for _, w := range []string{work, EvalSymlinks(work)} {
		d := filepath.Join(configDir, "projects", ProjectName(w))
		if !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	return dirs
}

// RemoveSession removes a session's file, and the folder of its own
// Claude Code may keep beside it.
func RemoveSession(dirs []string, sid string) {
	if sid == "" || strings.ContainsAny(sid, `/\`) || strings.Contains(sid, "..") {
		return
	}
	for _, dir := range dirs {
		_ = os.Remove(filepath.Join(dir, sid+".jsonl"))
		_ = os.RemoveAll(filepath.Join(dir, sid))
		if tmp := TempDir(dir); tmp != "" {
			_ = os.RemoveAll(filepath.Join(tmp, sid))
		}
	}
}

// TempDir is the folder Claude Code keeps its sessions' passing
// files in for the project whose sessions are in dir: the images each was
// given, one file for each, where nothing removed them (#912: 16, then 33
// in one conversation's). It is CLAUDE_CODE_TMPDIR's, else /tmp's,
// claude-<uid>, by the project's name; "" where Claude Code has no uid to
// name it by (Windows).
func TempDir(dir string) string {
	if runtime.GOOS == "windows" {
		return ""
	}
	root := os.Getenv("CLAUDE_CODE_TMPDIR")
	if root == "" {
		root = "/tmp"
	}
	return filepath.Join(root, fmt.Sprintf("claude-%d", os.Getuid()), filepath.Base(dir))
}

// TempLongest is how long a session's passing files are left, untouched
// and with no session file beside them, before a sweep removes them: the
// folder is the work folder's, whichever account's Claude Code it was, and
// another account's sessions are saved in another config folder, so a
// session still going has its files left as long as a session could.
const TempLongest = 24 * time.Hour

// untouchedFor says nothing in the folder at path changed for age.
func untouchedFor(path string, age time.Duration) bool {
	old := true
	_ = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			old = false
			return filepath.SkipAll
		}
		if fi, err := d.Info(); err != nil || time.Since(fi.ModTime()) <= age {
			old = false
			return filepath.SkipAll
		}
		return nil
	})
	return old
}

// SweepSessionDir removes from project folder dir the sessions untouched
// for longer than one is kept, and the temp files of those gone, but for
// those in kept; with runsOnly, only the runs' sessions (bridgesid.Is).
func SweepSessionDir(dir string, kept map[string]bool, runsOnly bool) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		sid, ok := strings.CutSuffix(e.Name(), ".jsonl")
		if !ok || e.IsDir() || kept[filepath.Join(dir, e.Name())] || runsOnly && !bridgesid.Is(sid) {
			continue
		}
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > IdleLongest+time.Minute {
			RemoveSession([]string{dir}, sid)
		}
	}
	tmp := TempDir(dir)
	if tmp == "" {
		return
	}
	entries, _ = os.ReadDir(tmp)
	for _, e := range entries {
		sid := e.Name()
		if !e.IsDir() || strings.HasPrefix(sid, ".") || runsOnly && !bridgesid.Is(sid) {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, sid+".jsonl")); err == nil {
			continue
		}
		if untouchedFor(filepath.Join(tmp, sid), TempLongest) {
			_ = os.RemoveAll(filepath.Join(tmp, sid))
		}
	}
}
