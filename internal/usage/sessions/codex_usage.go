package sessions

import "github.com/yetone/magpie/internal/usage/sessions/store"

func codexState(s *store.State) *store.CodexUsageState {
	if s.Codex == nil {
		s.Codex = &store.CodexUsageState{}
	}
	return s.Codex
}

func codexApply(s *store.State, change *store.CodexChange) {
	if change == nil {
		return
	}
	if old := change.Old; old != nil {
		s.UnuseAt(old.At, old.Model, spent(old.Usage.Raw()))
	}
	v := change.Value
	s.UseAt(v.At, v.Model, spent(v.Usage.Raw()))
}
