package gateway

import (
	"time"
)

// refusedLong is a request a conversation's member refused as too long:
// its own bytes as they came, at the time it was refused. A conversation
// only grows — so what is remembered holds — until its agent compacts
// it, and one smaller than what was refused may hold now — so what is
// remembered yields.
type refusedLong struct {
	at    time.Time
	bytes int
}

// noteOverflow remembers that c's model refused this conversation as too
// long at size bytes.
func (s *Server) noteOverflow(key string, c candidate, size int) {
	now := time.Now()
	s.overflowLearned.Lock()
	defer s.overflowLearned.Unlock()
	m := s.overflowLearned.m[key]
	if m == nil {
		m = map[string]refusedLong{}
		s.overflowLearned.m[key] = m
	}
	m[c.p.ID+"\x00"+c.model] = refusedLong{at: now, bytes: size}
	if len(s.overflowLearned.m) > 4096 {
		for k, m := range s.overflowLearned.m {
			old := true
			for _, r := range m {
				if now.Sub(r.at) <= stickKeep {
					old = false
				}
			}
			if old {
				delete(s.overflowLearned.m, k)
			}
		}
	}
}

// forgetOverflow drops what was remembered of c's model refusing this
// conversation: it has just answered it, whatever its size — the bridge
// that refused it a moment ago may take it now.
func (s *Server) forgetOverflow(key string, c candidate) {
	s.overflowLearned.Lock()
	defer s.overflowLearned.Unlock()
	m := s.overflowLearned.m[key]
	if m == nil {
		return
	}
	delete(m, c.p.ID+"\x00"+c.model)
	if len(m) == 0 {
		delete(s.overflowLearned.m, key)
	}
}

// behindOverflow puts, of cs, the members whose models refused this very
// conversation as too long at no more than size — what it is now, or has
// grown to since — behind the others, so the member that answered last
// is asked first instead (#3453). The rule that sends the turn to one of
// them has been heard (ruleOver has run); the member is still asked when
// every other member has failed: it is put behind, not out, and when it
// answers the memory of its refusal is dropped. A request smaller than
// what was refused — the agent has compacted the conversation — leaves
// the member where it was.
func (s *Server) behindOverflow(key string, cs []candidate, pl planned, size int) ([]candidate, planned) {
	if len(cs) < 2 || len(pl.order) != len(cs) {
		return cs, pl
	}
	// the conversation's map is read under the lock: another request of
	// the same conversation may be noting or forgetting in it at once
	s.overflowLearned.Lock()
	noted := s.overflowLearned.m[key]
	var behind, ready []candidate
	var behindW, readyW []Weighed
	for i, c := range cs {
		if r, ok := noted[c.p.ID+"\x00"+c.model]; ok && size >= r.bytes {
			behind, behindW = append(behind, c), append(behindW, pl.order[i])
			continue
		}
		ready, readyW = append(ready, c), append(readyW, pl.order[i])
	}
	s.overflowLearned.Unlock()
	if len(behind) == 0 || len(ready) == 0 {
		return cs, pl
	}
	pl.order = append(readyW, behindW...)
	return append(ready, behind...), pl
}
