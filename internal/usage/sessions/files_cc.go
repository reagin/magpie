package sessions

import (
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/yetone/magpie/internal/bridge/bridgesid"
	"github.com/yetone/magpie/internal/platform/dirent"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// ccFiles are the session files of an agent that keeps them as Claude Code
// does, under its folder's projects/: a session's own <id>.jsonl in its
// project's folder, its subagents' in <id>/subagents/, and the agents of
// its workflows (ultracode) in <id>/subagents/workflows/<run>/agent-*.jsonl
// — beside each run's journal.jsonl, which isn't a transcript.
func ccFiles(agent, dir string) []store.File {
	if !store.Reads(agent) {
		return nil
	}
	return heldFiles("cc\x00"+agent+"\x00"+dir, func() []store.File { return listCCFiles(agent, dir) })
}

// ccListed is each folder's last listCCFiles' paths and keys, in its
// order: its listing grown from none, a file at a time, was ~35 MB of a
// minute of the page's polls over 13 GB of Claude Code history (#2278),
// and making each file's path and key again was ~10 MB of every poll
// over ~15k sessions, while the listing is the same but for a file or
// two.
var ccListed sync.Map // dir → []ccName

type ccName struct{ path, key string }

// ccNames gives a file's path and key, the last listing's strings when
// they are the same, as they are for all but a file or two.
type ccNames struct {
	last []ccName
	at   int // where the last listing is read up to
	now  []ccName
	made bool // now is made: until a name isn't the last's at its place, now is last[:at]
}

// of is filepath.Join(dir, name) and agent+":"+id, as last listed.
func (c *ccNames) of(dir, name, agent, id string) (string, string) {
	// one file new or gone since is stepped over
	for i := c.at; i < min(c.at+2, len(c.last)); i++ {
		if l := c.last[i]; joinedIs(l.path, dir, name) && joinedIs(l.key, agent, id, ':') {
			c.keep(i, l)
			return l.path, l.key
		}
	}
	n := ccName{filepath.Join(dir, name), agent + ":" + id}
	c.keep(-1, n)
	return n.path, n.key
}

// keep has n, the last listing's ith name or a new one (-1), next in now.
func (c *ccNames) keep(i int, n ccName) {
	if !c.made && i == c.at {
		c.at++
		return
	}
	if !c.made {
		c.made = true
		c.now = append(make([]ccName, 0, len(c.last)+len(c.last)/8), c.last[:c.at]...)
	}
	if i >= 0 {
		c.at = i + 1
	}
	c.now = append(c.now, n)
}

// names are the names listed: the last listing's when they are all of it.
func (c *ccNames) names() []ccName {
	switch {
	case c.made:
		return slices.Clip(c.now)
	case c.at == len(c.last):
		return c.last
	}
	return slices.Clone(c.last[:c.at])
}

// joinedIs is whether s is a, sep, b: filepath.Join(a, b) for a clean a
// and a b without a separator, as a folder's entries are.
func joinedIs(s, a, b string, sep ...byte) bool {
	c := byte(filepath.Separator)
	if len(sep) > 0 {
		c = sep[0]
	}
	return len(s) == len(a)+1+len(b) && s[len(a)] == c && s[:len(a)] == a && s[len(a)+1:] == b
}

// bridged says id is the session of a Claude Code run the Claude
// subscription bridge started (bridgesid.Is), not one of the user's: the
// gateway counts every call of it already, under the agent that asked, and
// read here too it was counted again as a local session's (iwinux on X).
// It is the id alone that tells, so it holds wherever the run saved it: an
// account's folder or the user's own, a caller's project or magpie's, WSL.
func bridged(agent, id string) bool { return agent == "claude" && bridgesid.Is(id) }

func listCCFiles(agent, dir string) []store.File {
	projects := filepath.Join(dir, "projects")
	watch(dir) // statFiles reads only the projects that changed
	last, _ := ccListed.Load(dir)
	names := ccNames{last: func() []ccName { l, _ := last.([]ccName); return l }()}
	// listed into a list of its own kept from the last pass, and given as
	// the last pass's answer when it is the same once stat()ed
	key := "cc\x00" + agent + "\x00" + dir
	var out []store.File
	if b, ok := ccScratch.LoadAndDelete(key); ok {
		out = b.([]store.File)[:0]
	} else {
		out = make([]store.File, 0, len(names.last)+len(names.last)/8)
	}
	defer func() {
		// the last listing's names are kept already
		if names.made || names.at != len(names.last) {
			ccListed.Store(dir, names.names())
		}
	}()
	for _, project := range store.ReadDirectory(projects) {
		if !dirent.IsFolder(projects, project) {
			continue
		}
		root := filepath.Join(projects, project.Name())
		for _, e := range store.ReadDirectory(root) {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".jsonl") {
				if bridged(agent, strings.TrimSuffix(e.Name(), ".jsonl")) {
					continue
				}
				path, key := names.of(root, e.Name(), agent, strings.TrimSuffix(e.Name(), ".jsonl"))
				f := store.File{Agent: agent, Key: key, Path: path, Main: true}
				out = append(out, f)
			} else if dirent.IsFolder(root, e) && !bridged(agent, e.Name()) {
				path := filepath.Join(root, e.Name())
				subs := filepath.Join(path, "subagents")
				for _, sub := range store.ReadDirectory(subs) {
					if sub.IsDir() || !strings.HasSuffix(sub.Name(), ".jsonl") {
						continue
					}
					path, key := names.of(subs, sub.Name(), agent, e.Name())
					f := store.File{Agent: agent, Key: key, Path: path}
					out = append(out, f)
				}
				for _, run := range store.ReadDirectory(filepath.Join(subs, "workflows")) {
					if !dirent.IsFolder(filepath.Join(subs, "workflows"), run) {
						continue
					}
					dir := filepath.Join(subs, "workflows", run.Name())
					for _, sub := range store.ReadDirectory(dir) {
						if sub.IsDir() || !strings.HasPrefix(sub.Name(), "agent-") || !strings.HasSuffix(sub.Name(), ".jsonl") {
							continue
						}
						path, key := names.of(dir, sub.Name(), agent, e.Name())
						f := store.File{Agent: agent, Key: key, Path: path}
						out = append(out, f)
					}
				}
			}
		}
	}
	same := sameFiles{last: keptFiles(key)}
	for _, f := range statFiles(out, true) {
		same.add(f)
	}
	ccScratch.Store(key, out[:0])
	return sameAsKept(key, &same)
}
