package store

const RevisionFiles = 8

const RevisionEntries = 8192

func (s *CodexUsageState) Weight() int {
	if s == nil {
		return 0
	}
	return len(s.Entries) + len(s.Intervals) + len(s.Responses) + len(s.Models) + len(s.Compactions) + len(s.CounterBases)
}

func (s *ClaudeUsageState) Weight() int {
	if s == nil {
		return 0
	}
	if w := s.weighed.Load(); w > 0 {
		return int(w - 1)
	}
	n := s.CountWeight()
	s.weighed.Store(int64(n) + 1)
	return n
}

func (s *ClaudeUsageState) CountWeight() int {
	n := len(s.Messages)
	for _, branches := range s.Messages {
		for _, m := range branches {
			n += 1 + len(m.Previous) + len(m.Tools) + len(m.Blocks)
			for _, tool := range m.Tools {
				n += len(tool.Previous)
			}
			if n > RevisionEntries {
				return n
			}
		}
	}
	return n
}

func (s *State) RevisionWeight() int { return s.Codex.Weight() + s.Claude.Weight() }

func (s *State) WithoutRevisions() *State {
	if s.Codex == nil && s.Claude == nil {
		return s
	}
	c := *s
	c.Codex, c.Claude = nil, nil
	return &c
}
