package sessions

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/magpie/internal/platform/dirent"
	"github.com/yetone/magpie/internal/usage/sessions/agy"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// agyTranscripts are each conversation's transcript_full.jsonl in an agy
// data folder, keyed agy:<conversation id>.
func agyTranscripts(dir string) []store.File {
	if !store.Reads("agy") {
		return nil
	}
	brain := filepath.Join(dir, "brain")
	dirs, _ := os.ReadDir(brain)
	var out []store.File
	for _, d := range dirs {
		if !dirent.IsFolder(brain, d) {
			continue
		}
		p := filepath.Join(brain, d.Name(), ".system_generated", "logs", "transcript_full.jsonl")
		f := store.File{Agent: "agy", Key: "agy:" + d.Name(), Path: p, Main: true}
		if store.Stat(&f) {
			out = append(out, f)
		}
	}
	return out
}

// agyFold files each subagent's conversation under the conversation at
// the top of it (JohnRee97129809 on X: every subagent agy ran was listed
// as a conversation of its own, and the user's own were lost among
// them). agy keeps a subagent's conversation as it keeps any other, its
// own brain/<id>/ and conversations/<id>.db, and its row of
// conversation_summaries.db names the conversation that started it,
// parent_conversation_id (its nesting_depth how deep); agy's own list
// leaves it out. It goes under the key of the one at the top (a
// subagent's subagent too), as a subagent's file (main false), its own
// id in sid and the one that started it in parent: the session's
// subagents (subagentsOf). One whose parent isn't listed stays a
// conversation of its own. Its rev is marked, so a conversation read
// as one of its own is read again as a subagent's, which counts no
// prompts (parseAgy). Each WSL distro's are its own. The call sources
// keep each conversation's own id (agyCallFiles).
func agyFold(fs []store.File) []store.File {
	parents := map[string]map[string]string{} // distro → listed id → its parent
	for _, f := range fs {
		if f.Agent != "agy" {
			continue
		}
		in := parents[f.M().Wsl]
		if in == nil {
			in = map[string]string{}
			parents[f.M().Wsl] = in
		}
		p := ""
		if a := f.M().Agy; a != nil && store.SafeID.MatchString(a.Parent) {
			p = a.Parent
		}
		in[strings.TrimPrefix(f.Key, "agy:")] = p
	}
	for i := range fs {
		f := &fs[i]
		if f.Agent != "agy" {
			continue
		}
		in := parents[f.M().Wsl]
		id := strings.TrimPrefix(f.Key, "agy:")
		// up to the first whose parent isn't listed; a chain that comes
		// round (or runs past any agy nests) folds nothing
		root, n := id, 0
		for ; n < 64; n++ {
			up := in[root]
			if _, listed := in[up]; up == "" || !listed {
				break
			}
			if up == id {
				n = 64
				break
			}
			root = up
		}
		if root == id || n == 64 {
			continue
		}
		f.Key, f.Main = "agy:"+root, false
		m := f.W()
		m.SID, m.Parent, m.Rev = id, in[id], m.Rev+"\x00sub"
	}
	return fs
}

// agyTranscript reads a conversation as it was said: what the user typed,
// the model's thinking, text and tool calls, and the tools' results. A step
// written again is said as it was written last, where it was first.
func agyTranscript(path string, keep func([]byte) bool, add func(bool, store.Part) bool) error {
	if agy.RowOnly(path) {
		return nil
	}
	order, steps, err := agyStepsIn(path, keep)
	if err != nil {
		return err
	}
	for _, i := range order {
		for _, p := range agy.Parts(steps[i]) {
			if !add(p.Role != "assistant", p) {
				return nil
			}
		}
	}
	return nil
}

// agyStepsIn are the steps of a transcript a transcript shows (agy.Said),
// by their index, in the order each was first written; a step written
// again is kept as it was written last.
func agyStepsIn(path string, keep func([]byte) bool) (order []int, steps map[int]agy.Line, err error) {
	steps = map[int]agy.Line{}
	_, err = store.ScanAt(path, 0, nil, func(b []byte, _, _ int64) bool {
		said := false
		for _, k := range agy.Said {
			if bytes.Contains(b, k) {
				said = true
				break
			}
		}
		if !said || (keep != nil && !keep(b)) {
			return true
		}
		var l agy.Line
		if json.Unmarshal(b, &l) != nil || l.Step == nil {
			return true
		}
		if _, ok := steps[*l.Step]; !ok {
			order = append(order, *l.Step)
		}
		steps[*l.Step] = l
		return true
	})
	return order, steps, err
}
