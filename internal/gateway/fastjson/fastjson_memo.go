package fastjson

import (
	"hash/maphash"
	"slices"
	"sync"
	"sync/atomic"
)

// ShiftSpans copies old after replacing the top-level value starting at
// rawOffset (relative to Trim(body)) of length oldLen with newLen bytes.
func ShiftSpans(old []Span, rawOffset, oldLen, newLen int) []Span {
	if old == nil {
		return nil
	}
	delta := newLen - oldLen
	out := make([]Span, len(old))
	for i, m := range old {
		if m.V0 == rawOffset && m.V1 == rawOffset+oldLen {
			m.V1 += delta
		} else if m.K0 > rawOffset {
			m.K0 += delta
			m.K1 += delta
			m.V0 += delta
			m.V1 += delta
		}
		out[i] = m
	}
	return out
}

// MemoMin is the size from which Valid remembers what it found
// valid. A request body is decoded a dozen times or more on its way
// (modelOf, parse, the prompt, the conversation, the effort, the images…),
// and each Decode checked all of it again: ~2.5ms a time at 2 MB, a
// fifth of the CPU of serving it.
const MemoMin = 32 << 10

// validMemo is the last bodies found valid, by length and a hash under a
// seed of this process's own.
var validMemo struct {
	sync.Mutex
	sums [8]validEntry
	next int
}

// ForgetValid forgets every body found valid, so the next is scanned:
// a benchmark's cold run.
func ForgetValid() {
	validMemo.Lock()
	validMemo.sums = [len(validMemo.sums)]validEntry{}
	validMemo.Unlock()
}

type validSum struct {
	n   int
	sum uint64
}

// validEntry is a body remembered valid, and where its top level's
// members are, once a decode has split it (nil before, and for a body not
// an object).
type validEntry struct {
	validSum
	members []Span
}

// Span is a member of a body's top-level object: its key, quoted,
// at [k0, k1) and its value at [v0, v1), of the body trimmed (Trim).
type Span struct{ K0, K1, V0, V1 int }

// TopSplit, when set (tests), is told of each object of MemoMin or
// more that Decode splits at its members.
var TopSplit atomic.Pointer[func(data []byte)]

// LongBody is what Decode knows of a body of MemoMin or more:
// valid or not, and where its top level's members are. The members are
// remembered with the body, as its validity is: a request's body was split
// at its top level again by each of the dozen decodes it went through,
// each a walk over every byte of the conversation.
func LongBody(data []byte) (valid bool, members []Span) {
	if e, held := heldLongOf(data); held {
		return e.Valid, e.Members
	}
	s := validSum{len(data), validHash(data)}
	validMemo.Lock()
	i := slices.IndexFunc(validMemo.sums[:], func(e validEntry) bool { return e.validSum == s })
	if i >= 0 && validMemo.sums[i].members != nil {
		members = validMemo.sums[i].members
		validMemo.Unlock()
		return true, members
	}
	validMemo.Unlock()
	if i < 0 && !heldMember(data) {
		if f := ValidScanned.Load(); f != nil {
			(*f)(data)
		}
		if !Check(data) {
			return false, nil
		}
	}
	raw := Trim(data)
	if raw[0] == '{' {
		if f := TopSplit.Load(); f != nil {
			(*f)(data)
		}
		members = []Span{}
		EachMemberAt(raw, func(k0, k1, v0, v1 int) bool {
			members = append(members, Span{k0, k1, v0, v1})
			return true
		})
	}
	validMemo.Lock()
	if i = slices.IndexFunc(validMemo.sums[:], func(e validEntry) bool { return e.validSum == s }); i >= 0 {
		validMemo.sums[i].members = members
	} else {
		validMemo.sums[validMemo.next] = validEntry{s, members}
		validMemo.next = (validMemo.next + 1) % len(validMemo.sums)
	}
	validMemo.Unlock()
	return true, members
}

var validSeed = maphash.MakeSeed()

// validHash is data's sum in validMemo.
func validHash(data []byte) uint64 {
	if f := validHashed.Load(); f != nil {
		(*f)(data)
	}
	return maphash.Bytes(validSeed, data)
}

// validHashed, when set (tests), is told of each body validHash sums.
var validHashed atomic.Pointer[func(data []byte)]

// ValidScanned, when set (tests), is told of each body of MemoMin or
// more that Valid checks byte by byte.
var ValidScanned atomic.Pointer[func(data []byte)]

// Valid is json.Valid, without stepping through each byte by a call:
// the grammar, and the depth past which encoding/json gives up, are its.
// A long body found valid is remembered, and not checked again.
func Valid(data []byte) bool {
	if len(data) < MemoMin {
		return Check(data)
	}
	if e, held := heldLongOf(data); held {
		return e.Valid
	}
	if heldMember(data) {
		return true
	}
	s := validSum{len(data), validHash(data)}
	validMemo.Lock()
	known := slices.ContainsFunc(validMemo.sums[:], func(e validEntry) bool { return e.validSum == s })
	validMemo.Unlock()
	if known {
		return true
	}
	if f := ValidScanned.Load(); f != nil {
		(*f)(data)
	}
	if !Check(data) {
		return false
	}
	validMemo.Lock()
	validMemo.sums[validMemo.next] = validEntry{validSum: s}
	validMemo.next = (validMemo.next + 1) % len(validMemo.sums)
	validMemo.Unlock()
	return true
}
