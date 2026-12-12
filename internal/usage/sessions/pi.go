package sessions

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/yetone/magpie/internal/usage/sessions/claude"
	"github.com/yetone/magpie/internal/usage/sessions/pi"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// Pi writes a file per session, <time>_<session id>.jsonl, in a folder per
// working directory under its agent folder's sessions/ (or all in one
// folder of the user's choosing): a "session" header naming the id and the
// folder, then an entry per line. An assistant message carries its model
// and its usage, input without the cache and output with the reasoning; a
// tool's result may carry the usage of model work it did, and "usage",
// "compaction" and "branch_summary" entries theirs. A session forked from
// another starts with a copy of that one's entries, times and all, which
// are counted where they were first written. omp's sessions are the same
// kind (omp.go), with a title of the header's or a title_change entry's, and
// "model_usage" entries as Pi's "usage" ones.
//
// Each user message typed is a prompt and each assistant message a reply;
// the tools called are the assistant's toolCall content parts, and those a
// tool called in turn (a codemode script's) its result's nestedCalls. Pi
// has no tool for skills: one is called up by reading its SKILL.md, or by
// /skill:name, which puts the skill in the prompt as <skill name="…">.

func piFiles() []store.File { return piFilesIn(pi.Dir(), pi.SessionDir()) }

// piFilesIn are the sessions in a Pi folder, and in the folder it was told
// to keep them in ("" for none), with their subagents' (pi.Named,
// pi.SubagentFiles).
func piFilesIn(dir, sessionDir string) []store.File {
	if !store.Reads("pi") {
		return nil
	}
	paths, _ := filepath.Glob(filepath.Join(dir, "sessions", "*", "*.jsonl"))
	if d := sessionDir; d != "" {
		more, _ := filepath.Glob(filepath.Join(d, "*.jsonl"))
		paths = append(paths, more...)
	}
	out := pi.Named("pi", paths)
	if d := pi.SubagentSessionDir(dir); d != "" {
		out = pi.SubagentFiles(out, d)
	}
	return out
}

// path → [2]string{parentSession, id}

func piParse(s *store.State, b []byte, main bool) {
	at := store.TSAt(b, false)
	header := s.ID == "" && bytes.Contains(b, pi.Header)
	// a forked session's copy of the entries it was forked from
	copied := !s.More().Since.IsZero() && !at.IsZero() && at.Before(s.More().Since)
	if !copied {
		s.Saw(at, main)
	}
	want := header || bytes.Contains(b, pi.Info) || bytes.Contains(b, pi.Model) || bytes.Contains(b, pi.Retitle) ||
		!copied && (bytes.Contains(b, pi.Used) || bytes.Contains(b, pi.Asst) || bytes.Contains(b, pi.Nested)) ||
		(s.Title == "" || !copied && main) && bytes.Contains(b, pi.UserMsg)
	if !want {
		return
	}
	var l pi.Line
	if json.Unmarshal(b, &l) != nil {
		return
	}
	switch l.Type {
	case "session":
		if s.ID == "" {
			s.ID, s.Cwd = l.ID, l.Cwd
			if l.ParentSession != "" {
				s.Own().Since = at
			}
			if l.Title != "" {
				s.Own().Named = store.Title(l.Title)
			}
		}
	case "session_info":
		s.Own().Named = store.Title(l.Name)
	case "title_change":
		// omp's, one with each new title
		if l.Title != "" {
			s.Own().Named = store.Title(l.Title)
		}
	case "model_change":
		if l.ModelID != "" {
			s.Model = l.ModelID
		} else if _, id, ok := strings.Cut(l.Model, "/"); ok && id != "" {
			s.Model = id
		}
	case "usage", "model_usage":
		if !copied && l.Model != "" {
			s.UseAt(at, l.Model, l.Usage.Tokens())
		}
	case "compaction", "branch_summary":
		if !copied && s.Model != "" {
			s.UseAt(at, s.Model, l.Usage.Tokens())
		}
	case "message":
		m := l.Message
		if m == nil {
			return
		}
		switch m.Role {
		case "user":
			text := claude.Text(m.Content)
			skill := pi.SkillBlock(text)
			if main && !copied {
				if pi.Prompt(text) != "" || skill != "" {
					s.Day(store.DateOf(at)).Prompts++
				}
				s.Tool(at, "", skill)
			}
			if main && s.Title == "" {
				if s.Title = pi.Prompt(text); s.Title == "" && s.More().First == "" {
					s.Own().First = store.Untagged(text)
				}
			}
		case "assistant":
			if m.Model != "" {
				s.Model = m.Model
			}
			if copied {
				return
			}
			if main {
				s.Day(store.DateOf(at)).Replies++
			}
			var parts []pi.Part
			if json.Unmarshal(m.Content, &parts) == nil {
				for _, p := range parts {
					if p.Type == "toolCall" {
						s.Tool(at, p.Name, pi.SkillRead(p))
					}
				}
			}
			if m.Model != "" {
				s.UseAt(at, m.Model, m.Usage.Tokens())
			}
		default:
			if !copied && m.NestedCalls != nil {
				for _, c := range m.NestedCalls.Calls {
					s.Tool(at, c.Name, "")
				}
			}
			// a tool that did model work of its own, on the model in use
			if !copied && m.Usage != nil && s.Model != "" && !pi.SubagentsRead(s.Agent, pi.LeadID(s.ParsePath), m.Details) {
				s.UseAt(at, s.Model, m.Usage.Tokens())
			}
		}
	}
}
