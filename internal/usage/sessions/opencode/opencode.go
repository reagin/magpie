package opencode

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// Dir is OpenCode's data folder: $XDG_DATA_HOME/opencode, else
// ~/.local/share/opencode — on Windows too, where OpenCode keeps it there.
func Dir() string {
	if d := appdir.Getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "opencode")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "opencode")
}

// DB is OpenCode's database: $OPENCODE_DB (a path in the data
// folder unless absolute), else opencode.db there.
func DB() string {
	if p := appdir.Getenv("OPENCODE_DB"); p != "" && p != ":memory:" {
		if filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(Dir(), p)
	}
	return filepath.Join(Dir(), "opencode.db")
}

// Message is a message, a JSON document in either store.
type Message struct {
	ID   string `json:"id"`
	Role string `json:"role"`
	// ZCode's newer messages say modelId, which the key matches too (the
	// decoder takes a key in any case when none is spelt as it is)
	ModelID string `json:"modelID"`
	// the provider the reply came from: magpie's gateway is "magpie"
	ProviderID string `json:"providerID,omitempty"`
	// a reply's variant: the reasoning effort picked in OpenCode's model
	// menu for its prompt (high, max, low …; "default" or none when none
	// was). OpenCode 2 keeps it in model.variant (#680)
	Variant string `json:"variant,omitempty"`
	// what ended the reply, when something did: {name, data {message}}, or
	// in OpenCode 2 {type, message}
	Error json.RawMessage `json:"error,omitempty"`
	Time  struct {
		Created   int64 `json:"created"`
		Completed int64 `json:"completed"`
	} `json:"time"`
	Path *struct {
		Cwd string `json:"cwd"`
	} `json:"path"`
	Tokens *struct {
		Input     int `json:"input"`
		Output    int `json:"output"`
		Reasoning int `json:"reasoning"`
		Cache     struct {
			Read  int `json:"read"`
			Write int `json:"write"`
		} `json:"cache"`
	} `json:"tokens"`
	// ZCode: who a message is from; a prompt someone typed is a real_user's
	Semantics *struct {
		Origin string `json:"origin"`
	} `json:"semantics"`
	// OpenCode 2: the tools a reply called and the skills a message
	// brought in, as ocV2DB.messages reads them
	Calls []ocUse `json:"calls,omitempty"`
	// ZCode: where a message copied into another session came from
	// (zcDB.copied)
	Metadata *struct {
		ForkOrigin *struct {
			SessionID string `json:"sessionId"`
			MessageID string `json:"messageId"`
		} `json:"forkOrigin"`
	} `json:"metadata,omitempty"`
}

// ocUse is a tool called, or a skill brought in with no tool (Name "").
type ocUse struct {
	Name  string `json:"name,omitempty"`
	Skill string `json:"skill,omitempty"`
	At    int64  `json:"at,omitempty"`
}

// V2Calls is what an OpenCode 2 message's data says was called. A
// reply's content has a {"type":"tool","name",…,"state":{"input"}} for
// each tool, the skill tool's input {"id": <skill>}; a prompt whose skill
// was picked (@<skill> in the TUI) lists it in skills [{"id","name",…}];
// and a skill row, a skill brought in by itself
// (POST /api/experimental/session/{id}/skill), names it in skill.
func V2Calls(typ string, b []byte) []ocUse {
	var d struct {
		Content []struct {
			Type  string `json:"type"`
			Name  string `json:"name"`
			State struct {
				Input struct {
					ID string `json:"id"`
				} `json:"input"`
			} `json:"state"`
			Time struct {
				Created int64 `json:"created"`
			} `json:"time"`
		} `json:"content"`
		Skills []struct {
			ID string `json:"id"`
		} `json:"skills"`
		Skill string `json:"skill"`
	}
	if json.Unmarshal(b, &d) != nil {
		return nil
	}
	var out []ocUse
	switch typ {
	case "assistant":
		for _, c := range d.Content {
			if c.Type != "tool" || c.Name == "" {
				continue
			}
			k := ""
			if c.Name == "skill" {
				k = c.State.Input.ID
			}
			out = append(out, ocUse{Name: c.Name, Skill: k, At: c.Time.Created})
		}
	case "user":
		for _, k := range d.Skills {
			if k.ID != "" {
				out = append(out, ocUse{Skill: k.ID})
			}
		}
	case "skill":
		if d.Skill != "" {
			out = append(out, ocUse{Skill: d.Skill})
		}
	}
	return out
}

// Part is a part of a message: only its text is looked at, for a title.
type Part struct {
	Type      string `json:"type"`
	Text      string `json:"text"`
	Synthetic bool   `json:"synthetic"`
	Ignored   bool   `json:"ignored"`
}

// Roots gives each session the key of the session it ran under, the one
// at the top: a subagent's subagent counts there too.
func Roots(out []store.File, parent map[string]string) []store.File {
	for i := range out {
		root := out[i].M().SID
		for n := 0; parent[root] != "" && n < 64; n++ {
			root = parent[root]
		}
		out[i].Key = out[i].Agent + ":" + root
		out[i].W().Parent = parent[out[i].M().SID]
		out[i].Main = out[i].M().Parent == ""
	}
	return out
}

type DBStore struct {
	DB *sql.DB `json:"-"`
}

func HasTable(db *sql.DB, name string) bool {
	var n int
	return db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&n) == nil && n > 0
}

// Migrated is whether OpenCode 2 has copied every old session over.
func Migrated(db *sql.DB) bool {
	var b []byte
	if db.QueryRow(`SELECT value FROM kv WHERE key = 'migration.v1-v2'`).Scan(&b) != nil {
		return false
	}
	var v struct {
		Phase string `json:"phase"`
	}
	return json.Unmarshal(b, &v) == nil && v.Phase == "completed"
}

func (s DBStore) Info(sid string) (store.OcInfo, bool) {
	var i store.OcInfo
	err := s.DB.QueryRow(`SELECT id, COALESCE(parent_id, ''), directory, title, time_created, time_updated FROM session WHERE id = ?`, sid).
		Scan(&i.ID, &i.ParentID, &i.Directory, &i.Title, &i.Time.Created, &i.Time.Updated)
	return i, err == nil
}

func (s DBStore) rows(query, arg string) [][]byte {
	rows, err := s.DB.Query(query, arg)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out [][]byte
	for rows.Next() {
		var b []byte
		if rows.Scan(&b) == nil {
			out = append(out, b)
		}
	}
	return out
}

func (s DBStore) Messages(sid string) [][]byte {
	return s.rows(`SELECT data FROM message WHERE session_id = ?`, sid)
}

func (s DBStore) Parts(mid string) [][]byte {
	return s.rows(`SELECT data FROM part WHERE message_id = ? ORDER BY id`, mid)
}

type Files struct{ Root string }

func (s Files) Info(sid string) (store.OcInfo, bool) {
	ps, _ := filepath.Glob(filepath.Join(s.Root, "session", "*", sid+".json"))
	for _, p := range ps {
		var i store.OcInfo
		if b, err := os.ReadFile(p); err == nil && json.Unmarshal(b, &i) == nil {
			return i, true
		}
	}
	return store.OcInfo{}, false
}

func (s Files) docs(dir string) [][]byte {
	ps, _ := filepath.Glob(filepath.Join(s.Root, dir, "*.json"))
	sort.Strings(ps)
	var out [][]byte
	for _, p := range ps {
		if b, err := os.ReadFile(p); err == nil {
			out = append(out, b)
		}
	}
	return out
}

func (s Files) Messages(sid string) [][]byte { return s.docs(filepath.Join("message", sid)) }

func (s Files) Parts(mid string) [][]byte { return s.docs(filepath.Join("part", mid)) }

// DefaultTitle is the title OpenCode gives a session before it names it.
func DefaultTitle(t string) bool {
	return strings.HasPrefix(t, "New session - ") || strings.HasPrefix(t, "Child session - ")
}

func JSONFiles(root string) []store.File {
	if !store.Reads("opencode") {
		return nil
	}
	infos, _ := filepath.Glob(filepath.Join(root, "session", "*", "*.json"))
	src := Files{Root: root}
	var out []store.File
	parent := map[string]string{}
	for _, p := range infos {
		b, err := os.ReadFile(p)
		var i store.OcInfo
		if err != nil || json.Unmarshal(b, &i) != nil || i.ID == "" {
			continue
		}
		f := store.File{Agent: "opencode", Path: p, More: &store.FileMore{SID: i.ID, Oc: src}}
		if !store.Stat(&f) {
			continue
		}
		// a message's file is written again as its reply goes on
		f.Size = 0
		if es, err := os.ReadDir(filepath.Join(root, "message", i.ID)); err == nil {
			for _, e := range es {
				if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() {
					f.Size += fi.Size()
					if fi.ModTime().After(f.Mod.Time()) {
						f.Mod = store.ModOf(fi.ModTime())
					}
				}
			}
		}
		parent[i.ID] = i.ParentID
		out = append(out, f)
	}
	return Roots(out, parent)
}
