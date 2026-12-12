package store

import (
	"encoding/binary"
	"encoding/json"
	"slices"
	"time"
)

// what a kept state has, past its fixed fields (encodeState)
const (
	StHead = 1 << iota
	StContentHash
	StCdRead
	StTotal
	StClaude
	StCodexIdentity
	StMore
	// each day kept has its shares in peak hours (day.Peaks) after its skills
	StPeaks
)

func AppendStr(b []byte, s string) []byte {
	b = binary.AppendUvarint(b, uint64(len(s)))
	return append(b, s...)
}

func appendTokens(b []byte, t Tokens) []byte {
	b = binary.AppendVarint(b, int64(t.Input))
	b = binary.AppendVarint(b, int64(t.Output))
	b = binary.AppendVarint(b, int64(t.CacheRead))
	b = binary.AppendVarint(b, int64(t.CacheWrite))
	return binary.AppendVarint(b, int64(t.CacheWrite1h))
}

// appendTime is t, as time's own binary form (its instant and offset),
// or a 0 for the zero time.
func appendTime(b []byte, t time.Time) ([]byte, error) {
	if t == (time.Time{}) {
		return append(b, 0), nil
	}
	n := len(b)
	b = append(b, 0)
	b, err := t.AppendBinary(b)
	if err != nil {
		return nil, err
	}
	b[n] = byte(len(b) - n - 1)
	return b, nil
}

func appendNamedTokens(b []byte, n Named[Tokens]) []byte {
	b = binary.AppendUvarint(b, uint64(len(n)))
	for _, e := range n {
		b = AppendStr(b, e.Name)
		b = appendTokens(b, e.V)
	}
	return b
}

func appendNamedInt(b []byte, n Named[int]) []byte {
	b = binary.AppendUvarint(b, uint64(len(n)))
	for _, e := range n {
		b = AppendStr(b, e.Name)
		b = binary.AppendVarint(b, int64(e.V))
	}
	return b
}

// appendJSON is v as JSON, its length first: what few states have
// (Claude Code's revision window, a Codex identity, StateMore) is kept as
// json.Marshal has it, and read back by json.Unmarshal.
func appendJSON(b []byte, v any) ([]byte, error) {
	j, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	b = binary.AppendUvarint(b, uint64(len(j)))
	return append(b, j...), nil
}

// AppendBinary is st in the binary form. Every field the JSON form kept is
// here (TestCacheBinaryKnowsEveryField).
func (st *State) AppendBinary(b []byte) ([]byte, error) {
	var flags uint64
	if st.Head != (Digest{}) {
		flags |= StHead
	}
	if st.ContentHash != (Digest{}) {
		flags |= StContentHash
	}
	if st.CdRead {
		flags |= StCdRead
	}
	if st.Total != nil {
		flags |= StTotal
	}
	if st.Claude != nil {
		flags |= StClaude
	}
	if st.CodexIdentity != nil {
		flags |= StCodexIdentity
	}
	if st.StateMore != nil {
		flags |= StMore
	}
	if slices.ContainsFunc(st.Days, func(e Entry[*Day]) bool { return e.V != nil && e.V.Peaks != nil }) {
		flags |= StPeaks
	}
	b = binary.AppendUvarint(b, flags)
	b = AppendStr(b, st.Agent)
	if flags&StHead != 0 {
		b = append(b, st.Head[:]...)
	}
	b = binary.AppendVarint(b, int64(st.HeadSize))
	if flags&StContentHash != 0 {
		b = append(b, st.ContentHash[:]...)
	}
	b = binary.AppendVarint(b, st.Size)
	b = binary.AppendVarint(b, st.Mod)
	b = binary.AppendVarint(b, st.Off)
	b = AppendStr(b, st.ID)
	b = AppendStr(b, st.Cwd)
	b = AppendStr(b, st.Title)
	var err error
	if b, err = appendTime(b, st.Start); err != nil {
		return nil, err
	}
	if b, err = appendTime(b, st.Last); err != nil {
		return nil, err
	}
	b = appendNamedTokens(b, st.Models)
	b = binary.AppendUvarint(b, uint64(len(st.Days)))
	for _, e := range st.Days {
		b = AppendStr(b, e.Name)
		d := e.V
		if d == nil {
			b = append(b, 0)
			continue
		}
		b = append(b, 1)
		b = appendNamedTokens(b, d.Models)
		b = binary.AppendVarint(b, d.Active)
		b = binary.AppendUvarint(b, uint64(len(d.Hours)))
		for _, h := range d.Hours {
			b = binary.AppendUvarint(b, h)
		}
		b = binary.AppendVarint(b, int64(d.Prompts))
		b = binary.AppendVarint(b, int64(d.Replies))
		b = appendNamedInt(b, d.Tools)
		b = appendNamedInt(b, d.Skills)
		if flags&StPeaks != 0 {
			b = appendNamedTokens(b, d.Peaks)
		}
	}
	b = AppendStr(b, st.Entry)
	b = AppendStr(b, st.Msg)
	b = AppendStr(b, st.MsgModel)
	b = appendTokens(b, st.MsgUse)
	b = AppendStr(b, st.MsgDay)
	b = AppendStr(b, st.Model)
	if st.Total != nil {
		b = appendTokens(b, *st.Total)
	}
	b = AppendStr(b, st.Provider)
	if st.Claude != nil {
		if b, err = appendJSON(b, st.Claude); err != nil {
			return nil, err
		}
	}
	if st.CodexIdentity != nil {
		if b, err = appendJSON(b, st.CodexIdentity); err != nil {
			return nil, err
		}
	}
	if st.StateMore != nil {
		if b, err = appendJSON(b, st.StateMore); err != nil {
			return nil, err
		}
	}
	return b, nil
}
