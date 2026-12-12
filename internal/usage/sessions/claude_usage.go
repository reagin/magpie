package sessions

import (
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// claudeWindowOf is the window kept as entries.
func claudeWindowOf(entries []store.ClaudeWindowEntry) *store.ClaudeUsageState {
	w := &store.ClaudeUsageState{}
	w.Fill(entries)
	return w
}

func ccUsageState(p **store.ClaudeUsageState) *store.ClaudeUsageState {
	if *p == nil {
		*p = &store.ClaudeUsageState{}
	}
	return *p
}

func ccCount(s *store.State, m *store.ClaudeContribution, at time.Time, model string, tokens store.Tokens, main bool) {
	old, changed := m.Accept(at, model, tokens)
	if changed {
		if old != nil {
			s.UnuseAt(old.At, old.Model, old.Tokens)
		}
		s.UseAt(at, model, tokens)
	}
	if main && !m.Replied {
		m.Replied, m.ReplyDay = true, store.DateOf(at)
		s.Day(m.ReplyDay).Replies++
	}
}

// A later block can contain new tools even though its message usage repeats.
func ccTool(s *store.State, m *store.ClaudeContribution, at time.Time, id, name, skill string) {
	if store.IsRouterSkill(skill) {
		skill = ""
	}
	if id == "" {
		s.Tool(at, name, skill)
		return
	}
	if m.Tools == nil {
		m.Tools = make(map[string]store.ClaudeToolUsage)
	}
	var previous []store.ClaudeToolVersion
	if old, ok := m.Tools[id]; ok {
		if old.Name == name && old.Skill == skill {
			if at.After(old.Updated) {
				old.Updated = at
				m.Tools[id] = old
			}
			return
		}
		if at.IsZero() || !old.Updated.IsZero() && !at.After(old.Updated) {
			return
		}
		for _, v := range old.Previous {
			if v.Name == name && v.Skill == skill {
				return
			}
		}
		previous = append(append([]store.ClaudeToolVersion(nil), old.Previous...), store.ClaudeToolVersion{Name: old.Name, Skill: old.Skill})
		d := s.Day(store.DateOf(old.At))
		if old.Name != "" {
			*d.Tools.At(old.Name)--
		}
		if old.Skill != "" {
			*d.Skills.At(old.Skill)--
		}
	}
	m.Tools[id] = store.ClaudeToolUsage{At: at, Updated: at, Name: name, Skill: skill, Previous: previous}
	s.Tool(at, name, skill)
}
