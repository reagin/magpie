package store

// Link notes uuid as the file's latest message. Only a uuid as Claude
// Code makes them, random, tells a copy: a file whose writer numbers its
// messages, or names them "u" as tests do, shares them with every other.
func (s *State) Link(uuid string) {
	if !CCRandomUUID(uuid) {
		return
	}
	if s.More().Root == "" {
		s.Own().Root = uuid
	}
	s.Own().Leaf = uuid
}

// CCRandomUUID reports whether u is a version 4 uuid, as Claude Code's
// message uuids are.
func CCRandomUUID(u string) bool {
	if len(u) != 36 || u[14] != '4' {
		return false
	}
	for i := 0; i < 36; i++ {
		c := u[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F') {
				return false
			}
		}
	}
	return true
}
