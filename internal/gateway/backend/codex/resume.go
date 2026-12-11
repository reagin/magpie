package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/platform/edit"
	"github.com/yetone/magpie/internal/platform/steady"
	"github.com/yetone/magpie/internal/provider"
)

// codexSpawnsKept is how many subagent threads are remembered, the latest.
const codexSpawnsKept = 512

// codexSpawnKeep is how long a subagent thread's model is remembered after
// its last request.
const codexSpawnKeep = 30 * 24 * time.Hour

type codexSpawn struct {
	Model string    `json:"model"`
	At    time.Time `json:"at"`
}

// Spawns is the model each Codex subagent thread was spawned on, by
// its thread id.
type Spawns struct {
	mu   sync.Mutex
	m    map[string]codexSpawn
	from string // the file m was read from
}

func codexSpawnsPath() string {
	return filepath.Join(filepath.Dir(provider.Path()), "codex-subagents.json")
}

// Moved notes asked as thread's model in place of from, the model it was
// spawned on, which magpie no longer serves.
func (c *Spawns) Moved(thread, from, asked string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if v, ok := c.m[thread]; !ok || v.Model != from {
		return
	}
	now := time.Now()
	c.m[thread] = codexSpawn{Model: asked, At: now}
	c.save(c.from, now)
}

// Keep notes asked as thread's model when thread is new, and says the
// model it was spawned on when that isn't asked.
func (c *Spawns) Keep(thread, asked string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	path := codexSpawnsPath()
	if c.m == nil || c.from != path {
		c.m, c.from = readCodexSpawns(path), path
	}
	now := time.Now()
	if v, ok := c.m[thread]; ok && now.Sub(v.At) < codexSpawnKeep {
		v.At = now
		c.m[thread] = v
		if v.Model != asked {
			return v.Model
		}
		return ""
	}
	c.m[thread] = codexSpawn{Model: asked, At: now}
	// written as a thread is first seen, once a spawn, not once a request
	c.save(path, now)
	return ""
}

func readCodexSpawns(path string) map[string]codexSpawn {
	m := map[string]codexSpawn{}
	b, err := os.ReadFile(path)
	if err != nil {
		return m
	}
	// a file that can't be read is no memory: each thread is noted afresh
	if fastjson.Decode(b, &m) != nil {
		return map[string]codexSpawn{}
	}
	return m
}

// save writes the latest threads, only for this user to read. Called
// with c.mu held.
func (c *Spawns) save(path string, now time.Time) {
	ids := make([]string, 0, len(c.m))
	for id, v := range c.m {
		if now.Sub(v.At) >= codexSpawnKeep || v.Model == "" {
			delete(c.m, id)
			continue
		}
		ids = append(ids, id)
	}
	if len(ids) > codexSpawnsKept {
		sort.Slice(ids, func(i, j int) bool { return c.m[ids[i]].At.After(c.m[ids[j]].At) })
		for _, id := range ids[codexSpawnsKept:] {
			delete(c.m, id)
		}
	}
	b, err := json.Marshal(c.m)
	if err != nil {
		return
	}
	if os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return
	}
	path, err = edit.Target(path) // a symlink stays, its target written
	if err != nil {
		return
	}
	tmp := path + ".magpie-tmp"
	if os.WriteFile(tmp, b, 0o600) != nil {
		return
	}
	if steady.Rename(tmp, path) != nil {
		os.Remove(tmp)
	}
}
