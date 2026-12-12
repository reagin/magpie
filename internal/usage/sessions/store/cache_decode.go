package store

import (
	"slices"
	"unique"
)

// Share has st's strings that many files repeat held once: an agent run
// by a script gives each of its sessions the same prompt, and a long
// history's 23.7k copies of one ~420-byte title, with its cwds and model
// names, were 11 of the 54 MB its kept parses held.
func (st *State) Share() {
	if st.StateMore.Zero() {
		st.StateMore = nil // an old cache's, or one Unmarshal made for an empty value
	}
	for _, s := range []*string{&st.Title, &st.Cwd, &st.Model, &st.Provider, &st.MsgModel, &st.MsgDay} {
		if *s != "" {
			*s = unique.Make(*s).Value()
		}
	}
	if m := st.StateMore; m != nil {
		for _, s := range []*string{&m.First, &m.Named, &m.CodexNickname} {
			if *s != "" {
				*s = unique.Make(*s).Value()
			}
		}
	}
	if id := st.CodexIdentity; id != nil {
		for _, s := range []*string{&id.Role, &id.ParentSession, &id.RootSession} {
			if *s != "" {
				*s = unique.Make(*s).Value()
			}
		}
	}
	// a file of one day (15,345 of a long history's 15,624) has that day's
	// models as its own: held once, they were ~10 of the 28MB kept. A kept
	// state is never written: a parse writes a clone, which holds them apart.
	if len(st.Days) == 1 {
		if d := st.Days[0].V; d != nil && slices.Equal(d.Models, st.Models) {
			d.Models = st.Models
		}
	}
}
