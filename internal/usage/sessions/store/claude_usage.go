package store

import (
	"container/list"
	"encoding/json"
	"sync/atomic"
	"time"
)

// ClaudeUsageState tracks message revisions while a source is live. It is
// kept on disk with the read it belongs to (MarshalJSON, writeCallRevisions);
// a changed source without one reconstructs it from its first line.
type ClaudeUsageState struct {
	Messages map[string]map[string]*ClaudeContribution `json:"messages,omitempty"`
	recent   list.List
	entries  int
	// what finish evicted, for message to use again: a history's read
	// made a contribution, its branches and its maps for every message,
	// and threw all but the last few thousand away (~1.5 GB on a first
	// start's read of a 21 GB Claude Code history, #2278)
	Free         []*ClaudeContribution `json:"-"`
	freeBranches []map[string]*ClaudeContribution
	// weighed is weight()+1 once asked, 0 after a change: a usage build
	// trimmed the kept windows after every file it read, and walked each
	// window's maps again each time (0.86s of ~14s rebuilding the request
	// cache after an upgrade). message and finish, the only ways a line
	// changes the window, reset it.
	weighed atomic.Int64
}

// claudeFree is how many evicted contributions are kept to use again:
// one is evicted for each one made once the window is full.
const claudeFree = 16

// claudeFreeMap is the most a map of an evicted contribution may hold to
// be used again: clear keeps a map's room, and one long message's would
// stay with a short one's.
const claudeFreeMap = 64

// Each active file keeps a recent window even when the whole source exceeds
// the shared index budget. Older messages fall back to the original reader
// behavior; their complete replay history is not retained.
const ClaudeRevisionEntries = RevisionEntries / RevisionFiles

type ClaudeContribution struct {
	key      string
	node     *list.Element
	weight   int
	Request  string                     `json:"request,omitempty"`
	Usage    *ClaudeUsageVersion        `json:"usage,omitempty"`
	Updated  time.Time                  `json:"updated"`
	Previous []ClaudeUsageVersion       `json:"previous,omitempty"`
	ReplyDay string                     `json:"reply_day,omitempty"`
	Replied  bool                       `json:"replied,omitempty"`
	Tools    map[string]ClaudeToolUsage `json:"tools,omitempty"`
	Call     int                        `json:"call"`
	Began    time.Time                  `json:"began"`
	Blocks   map[string]bool            `json:"blocks,omitempty"`
}

// Key is the message id the contribution is kept under in its state's
// Messages.
func (c *ClaudeContribution) Key() string { return c.key }

type ClaudeUsageVersion struct {
	At    time.Time `json:"at"`
	Model string    `json:"model"`
	Tokens
}

type ClaudeToolUsage struct {
	At          time.Time `json:"at"`
	Updated     time.Time `json:"updated"`
	Name, Skill string
	Previous    []ClaudeToolVersion `json:"previous,omitempty"`
}

type ClaudeToolVersion struct{ Name, Skill string }

// ClaudeWindowEntry is one contribution of a window, oldest first, as its
// eviction order has them.
type ClaudeWindowEntry struct {
	Key string              `json:"key"`
	M   *ClaudeContribution `json:"m"`
}

// Window is r's contributions in their eviction order, to keep on disk.
func (r *ClaudeUsageState) Window() []ClaudeWindowEntry {
	var out []ClaudeWindowEntry
	for e := r.recent.Front(); e != nil; e = e.Next() {
		m := e.Value.(*ClaudeContribution)
		out = append(out, ClaudeWindowEntry{m.key, m})
	}
	return out
}

func (r *ClaudeUsageState) Fill(entries []ClaudeWindowEntry) {
	r.Messages = map[string]map[string]*ClaudeContribution{}
	for _, e := range entries {
		m := e.M
		if m == nil {
			continue
		}
		m.key = e.Key
		m.weight = m.entryWeight()
		m.node = r.recent.PushBack(m)
		r.entries += m.weight
		branches := r.Messages[e.Key]
		if branches == nil {
			branches = map[string]*ClaudeContribution{}
			r.Messages[e.Key] = branches
		}
		branches[m.Request] = m
	}
}

// A summary's window is kept in sessions.json with it, so a session that grew
// while magpie was not running is read on, not again from its first line: a
// live 2 GB one took seconds of the first Sessions list after every update
// (#3493). Only a few bounded windows are kept at once (trimSummaryRevisions).
func (r *ClaudeUsageState) MarshalJSON() ([]byte, error) { return json.Marshal(r.Window()) }

func (r *ClaudeUsageState) UnmarshalJSON(b []byte) error {
	var entries []ClaudeWindowEntry
	if err := json.Unmarshal(b, &entries); err != nil {
		return err
	}
	r.Fill(entries)
	return nil
}

// Message only joins identities with compatible request IDs. Missing request
// IDs can adopt the sole known branch; a conflict keeps a separate branch.
// With neither ID there is no evidence that two lines are the same call.
func (r *ClaudeUsageState) Message(id, request string) *ClaudeContribution {
	if id == "" && request == "" {
		return &ClaudeContribution{Call: -1}
	}
	r.weighed.Store(0)
	// the key is looked up from a buffer and made a string only to be
	// kept: every line of a message looks it up, one keeps it
	var buf [96]byte
	kb := append(buf[:0], "message:"...)
	kb = append(kb, id...)
	if id == "" {
		kb = append(append(buf[:0], "request:"...), request...)
	}
	if r.Messages == nil {
		r.Messages = make(map[string]map[string]*ClaudeContribution)
	}
	key := ""
	branches := r.Messages[string(kb)]
	if branches == nil {
		key = string(kb)
		if n := len(r.freeBranches); n > 0 {
			branches = r.freeBranches[n-1]
			r.freeBranches[n-1] = nil
			r.freeBranches = r.freeBranches[:n-1]
		} else {
			branches = make(map[string]*ClaudeContribution)
		}
		r.Messages[key] = branches
	}
	if m := branches[request]; m != nil {
		return m
	}
	if len(branches) == 1 {
		if request == "" {
			for _, m := range branches {
				return m
			}
		} else if m := branches[""]; m != nil {
			delete(branches, "")
			m.Request = request
			branches[request] = m
			return m
		}
	}
	if key == "" {
		for _, m := range branches {
			key = m.key // the same string, made once
			break
		}
		if key == "" {
			key = string(kb)
		}
	}
	var m *ClaudeContribution
	if n := len(r.Free); n > 0 {
		m = r.Free[n-1]
		r.Free[n-1] = nil
		r.Free = r.Free[:n-1]
		m.Request, m.Call, m.key = request, -1, key
	} else {
		m = &ClaudeContribution{Request: request, Call: -1, key: key}
	}
	m.node = r.recent.PushBack(m)
	branches[request] = m
	return m
}

// Finish accounts for changes made by this line and evicts the least recently
// used contributions. It never throws away the file's append offset or the
// current message's usage. Weight includes nested revision, block and tool IDs.
func (r *ClaudeUsageState) Finish(m *ClaudeContribution) {
	r.weighed.Store(0)
	if m.node == nil {
		return
	}
	n := m.entryWeight()
	if n > ClaudeRevisionEntries {
		// One exceptionally long message can fill the window by itself. Keep its
		// latest contribution (the original last-message rule), not its history.
		m.Previous, m.Tools, m.Blocks = nil, nil, nil
		n = m.entryWeight()
	}
	r.entries += n - m.weight
	m.weight = n
	r.recent.MoveToBack(m.node)
	for r.entries > ClaudeRevisionEntries {
		e := r.recent.Front()
		old := e.Value.(*ClaudeContribution)
		branches := r.Messages[old.key]
		delete(branches, old.Request)
		if len(branches) == 0 {
			delete(r.Messages, old.key)
			if len(r.freeBranches) < claudeFree {
				r.freeBranches = append(r.freeBranches, branches)
			}
		}
		r.entries -= old.weight
		r.recent.Remove(e)
		old.node = nil
		if len(r.Free) < claudeFree {
			r.Free = append(r.Free, old.reset())
		}
	}
}

// reset is m emptied to be used again, keeping its maps' and list's room
// when they are small. Nothing else holds an evicted contribution: clone
// copies each, and window reads only those still in the window.
func (m *ClaudeContribution) reset() *ClaudeContribution {
	tools, blocks, previous := m.Tools, m.Blocks, m.Previous[:0]
	if len(tools) > claudeFreeMap {
		tools = nil
	}
	if len(blocks) > claudeFreeMap {
		blocks = nil
	}
	if cap(previous) > claudeFreeMap {
		previous = nil
	}
	clear(tools)
	clear(blocks)
	*m = ClaudeContribution{Tools: tools, Blocks: blocks, Previous: previous}
	return m
}

func (m *ClaudeContribution) entryWeight() int {
	n := 2 + len(m.Previous) + len(m.Tools) + len(m.Blocks)
	for _, tool := range m.Tools {
		n += len(tool.Previous)
	}
	return n
}

// Accept replaces a contribution only for an unseen, later revision. Exact
// replays keep their original date, and replayed old snapshots cannot undo a
// later block even when the replay was written with a new timestamp.
func (m *ClaudeContribution) Accept(at time.Time, model string, tokens Tokens) (*ClaudeUsageVersion, bool) {
	old := m.Usage
	if old != nil {
		if old.Model == model && old.Tokens == tokens {
			// Later blocks often repeat the same usage. Their timestamps
			// still bound the revision order, even though the contribution
			// keeps its original date. A modified replay of one of these
			// blocks must not become a new revision merely by appearing later.
			if at.After(m.Updated) {
				m.Updated = at
			}
			return old, false
		}
		for _, v := range m.Previous {
			if v.Model == model && v.Tokens == tokens {
				return old, false
			}
		}
		if at.IsZero() || !m.Updated.IsZero() && !at.After(m.Updated) {
			return old, false
		}
		m.Previous = append(m.Previous, *old)
	}
	m.Usage = &ClaudeUsageVersion{At: at, Model: model, Tokens: tokens}
	m.Updated = at
	return old, true
}

func (r *ClaudeUsageState) Clone() *ClaudeUsageState {
	if r == nil {
		return nil
	}
	c := &ClaudeUsageState{Messages: make(map[string]map[string]*ClaudeContribution, len(r.Messages))}
	for key, branches := range r.Messages {
		copied := make(map[string]*ClaudeContribution, len(branches))
		for request, m := range branches {
			n := *m
			n.node = nil
			if m.Usage != nil {
				v := *m.Usage
				n.Usage = &v
			}
			n.Previous = append([]ClaudeUsageVersion(nil), m.Previous...)
			if m.Blocks != nil {
				n.Blocks = make(map[string]bool, len(m.Blocks))
				for id, seen := range m.Blocks {
					n.Blocks[id] = seen
				}
			}
			if m.Tools != nil {
				n.Tools = make(map[string]ClaudeToolUsage, len(m.Tools))
				for id, tool := range m.Tools {
					tool.Previous = append([]ClaudeToolVersion(nil), tool.Previous...)
					n.Tools[id] = tool
				}
			}
			copied[request] = &n
		}
		c.Messages[key] = copied
	}
	for e := r.recent.Front(); e != nil; e = e.Next() {
		m := e.Value.(*ClaudeContribution)
		n := c.Messages[m.key][m.Request]
		n.node = c.recent.PushBack(n)
		c.entries += n.weight
	}
	return c
}
