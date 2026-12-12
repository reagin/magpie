package agy

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/dirent"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// Dir is agy's data folder, ~/.gemini/antigravity-cli.
func Dir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".gemini", "antigravity-cli")
}

// T3 Code (pingdotgg/t3code) runs agy for each Antigravity instance of
// its own, as an ACP server on the instance's Google sign-in:
// `agy acp --gemini-dir <profile> --app-data-dir antigravity-acp`, the
// profile being <T3 Code's folder>/userdata/providers/antigravity/<sha256
// of the instance id> (antigravityAuthSupport.ts), T3 Code's folder
// $T3CODE_HOME or ~/.t3 (dev in place of userdata for a T3 Code run from
// its dev server). agy writes each conversation there as it does in its own folder
// (agy 1.5.10 in a sandbox against a fake Gemini endpoint:
// brain/<id>/.system_generated/logs/transcript_full.jsonl and
// conversations/<id>.db under antigravity-acp), and its requests go to
// Google, not through magpie, so they are counted from those files
// (zzzkl on X: agy's calls in T3 Code weren't on Usage → Requests, a
// plain agy's were).
func T3Dirs() []string {
	home, _ := os.UserHomeDir()
	return T3DirsIn(appdir.T3Code(home))
}

// T3DirsIn are the agy profiles in the T3 Code folder base.
func T3DirsIn(base string) []string {
	var out []string
	for _, state := range []string{"userdata", "dev"} {
		root := filepath.Join(base, state, "providers", "antigravity")
		dirs, _ := os.ReadDir(root)
		for _, d := range dirs {
			if dirent.IsFolder(root, d) {
				out = append(out, filepath.Join(root, d.Name(), "antigravity-acp"))
			}
		}
	}
	return out
}

// CallOnlyDirs are ACP folders outside the CLI's resumable sessions:
// the default ACP server's folder (#8355) and each T3 Code profile's
func CallOnlyDirs() []string {
	dirs := []string{filepath.Join(filepath.Dir(Dir()), "antigravity-acp")}
	return append(dirs, T3Dirs()...)
}

// CallStat adds the transcript f's conversation database and its
// write-ahead log to f's size and time, as a call source.
func CallStat(f *store.File) {
	for _, p := range DBFiles(f.Path) {
		if fi, err := os.Stat(p); err == nil {
			f.Size += fi.Size()
			if fi.ModTime().After(f.Mod.Time()) {
				f.Mod = store.ModOf(fi.ModTime())
			}
		}
	}
}

// ConversationDB is the database of the conversation whose transcript
// is at transcript: <data folder>/conversations/<id>.db for
// <data folder>/brain/<id>/.system_generated/logs/transcript_full.jsonl.
func ConversationDB(transcript string) string {
	conv := filepath.Dir(filepath.Dir(filepath.Dir(transcript)))
	return filepath.Join(filepath.Dir(filepath.Dir(conv)), "conversations", filepath.Base(conv)+".db")
}

// DBFiles are the database of transcript's conversation and its
// write-ahead log.
func DBFiles(transcript string) []string {
	db := ConversationDB(transcript)
	return []string{db, db + "-wal"}
}

// GenStep is the step a generator answered: its "last_step_index" n,
// in field 1.20, is step n+1.
func GenStep(b []byte) (int, bool) {
	step, ok := 0, false
	_ = PbWalk(b, func(num int, v uint64, d []byte) {
		if num != 1 || d == nil {
			return
		}
		_ = PbWalk(d, func(n int, v uint64, d []byte) {
			if n != 20 || d == nil {
				return
			}
			var key, val string
			_ = PbWalk(d, func(n int, v uint64, d []byte) {
				switch {
				case d == nil:
				case n == 1:
					key = string(d)
				case n == 2:
					val = string(d)
				}
			})
			if key == "last_step_index" {
				if i, err := strconv.Atoi(strings.TrimSpace(val)); err == nil && i >= 0 {
					step, ok = i+1, true
				}
			}
		})
	})
	return step, ok
}

type Step struct {
	Step      *int   `json:"step_index"`
	Source    string `json:"source"`
	CreatedAt string `json:"created_at"`
	Input     *int   `json:"input_tokens"`
	CacheRead *int   `json:"cache_read_tokens"`
	Output    *int   `json:"output_tokens"`
}

var Tokens = []byte(`"output_tokens"`)

// Call is a model's step as a call.
func Call(st *store.CallFile, s Step) (store.Call, bool) {
	if s.Source != "MODEL" || s.Step == nil || s.Input == nil || s.Output == nil {
		return store.Call{}, false
	}
	t, err := time.Parse(time.RFC3339, s.CreatedAt)
	if err != nil {
		return store.Call{}, false
	}
	c := store.Call{Agent: "agy", Time: t, Session: st.Session, File: st.Path, Tokens: store.Tokens{Input: *s.Input, Output: *s.Output}}
	if s.CacheRead != nil {
		c.CacheRead = *s.CacheRead
	}
	if c.Tokens.Zero() {
		return store.Call{}, false
	}
	c.Msg = st.Str("agy:" + st.Session + ":" + strconv.Itoa(*s.Step))
	return c, true
}
