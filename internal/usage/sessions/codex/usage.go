package codex

import "github.com/yetone/magpie/internal/usage/sessions/store"

func State(s *store.State) *store.CodexUsageState {
	if s.Codex == nil {
		s.Codex = &store.CodexUsageState{}
	}
	return s.Codex
}

func Apply(s *store.State, change *store.CodexChange) {
	if change == nil {
		return
	}
	if old := change.Old; old != nil {
		s.UnuseAt(old.At, old.Model, store.CodexSpent(old.Usage.Raw()))
	}
	v := change.Value
	s.UseAt(v.At, v.Model, store.CodexSpent(v.Usage.Raw()))
}
