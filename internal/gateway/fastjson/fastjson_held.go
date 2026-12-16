package fastjson

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"unsafe"
)

// heldBodies are the request bodies being served (Hold). A raw value
// Decode finds inside one of them is that body's own bytes, not a
// copy. Each reader of a request decodes its messages into raw values —
// the images, the conversation's id, the prompt, the edits, the chat
// parse — and each copied every message: a 1.5 MB body allocated ~60 MB
// on its way through a group, and three agents sending such bodies at once
// held the heap at ~310 MB (yg6888 on X: ~1 GB). A copy is still made of
// anything else decoded — a buffer a stream fills again, a scanner's line,
// a body built and changed in place — since a raw value of it could be
// written over under its holder.
var heldBodies struct {
	sync.Mutex
	list atomic.Pointer[[][]byte]
	// kept: what a reader keeps with a held body (KeepWithHeld), by the
	// body's first byte
	kept map[*byte]any
	// long: what LongBody found of a held body, by its first byte
	long map[*byte]LongFacts
	// text: long decoded strings, by held body and raw string span
	text map[*byte]map[heldStringSpan]*heldString
}

// LongFacts is what LongBody found of a held body: valid or not, and its
// top level's members.
type LongFacts struct {
	N       int
	Valid   bool
	Members []Span
}

// heldBodiesMost bounds heldBodies: a body past it is decoded with copies, as
// before, rather than the list growing with requests whose context never
// ends (a test's, a caller's own).
const heldBodiesMost = 64

// heldShareMost bounds how much bigger than a shared value the body it
// keeps alive may be (InHeld).
const heldShareMost = 16

// Hold shares body's bytes with what Decode reads from it until
// ctx is done. body must be the request's as read, which nothing writes
// to: a request body is read whole once (readRequestBody) and only read
// after. The list keeps body itself, not its address, so its memory can't
// be handed to another allocation while it is listed.
func Hold(ctx context.Context, body []byte) {
	if len(body) < MemoMin || ctx.Done() == nil {
		return // a short body's copies cost little; one never released would stay listed
	}
	if release := HoldScoped(body, nil); release != nil {
		context.AfterFunc(ctx, release)
	}
}

// HoldScoped holds body until the returned release function runs, with no
// context.AfterFunc goroutine. When pre is non-nil, its validated top-level
// member spans are recorded immediately so readers never re-validate or hash
// a rewritten body. Returns nil when body is short, already held, or past
// heldBodiesMost.
func HoldScoped(body []byte, pre *LongFacts) func() {
	if len(body) < MemoMin {
		return nil
	}
	key := unsafe.SliceData(body)
	heldBodies.Lock()
	old := heldBodies.list.Load()
	var cur [][]byte
	if old != nil {
		cur = *old
	}
	if len(cur) >= heldBodiesMost || slices.ContainsFunc(cur, func(b []byte) bool { return unsafe.SliceData(b) == key }) {
		heldBodies.Unlock()
		return nil // held already: one release ends it
	}
	next := append(slices.Clip(cur), body)
	heldBodies.list.Store(&next)
	if pre != nil && pre.N == len(body) {
		if heldBodies.long == nil {
			heldBodies.long = map[*byte]LongFacts{}
		}
		heldBodies.long[key] = *pre
	}
	heldBodies.Unlock()
	var unchanged func()
	if checkHeldBody != nil {
		unchanged = checkHeldBody(body)
	}
	return func() {
		if unchanged != nil {
			unchanged()
		}
		heldBodies.Lock()
		defer heldBodies.Unlock()
		cur := *heldBodies.list.Load()
		i := slices.IndexFunc(cur, func(b []byte) bool { return unsafe.SliceData(b) == key })
		if i < 0 {
			return
		}
		delete(heldBodies.kept, key)
		delete(heldBodies.long, key)
		delete(heldBodies.text, key)
		next := slices.Delete(slices.Clone(cur), i, i+1)
		heldBodies.list.Store(&next)
	}
}

// HeldCount is how many bodies are held now.
func HeldCount() int {
	if l := heldBodies.list.Load(); l != nil {
		return len(*l)
	}
	return 0
}

// HeldValue is what a reader kept with body while it is held
// (KeepWithHeld), and whether there is one.
func HeldValue(body []byte) (any, bool) {
	heldBodies.Lock()
	defer heldBodies.Unlock()
	v, ok := heldBodies.kept[unsafe.SliceData(body)]
	return v, ok
}

// KeepWithHeld keeps v with body while body is held, whole, and is
// whether it was: a body no longer held may be freed, and its memory
// given to another body that would read as this one. It replaces what
// was kept with it before.
func KeepWithHeld(body []byte, v any) bool {
	key := unsafe.SliceData(body)
	heldBodies.Lock()
	defer heldBodies.Unlock()
	l := heldBodies.list.Load()
	if l == nil || !slices.ContainsFunc(*l, func(b []byte) bool { return unsafe.SliceData(b) == key && len(b) == len(body) }) {
		return false
	}
	if heldBodies.kept == nil {
		heldBodies.kept = map[*byte]any{}
	}
	heldBodies.kept[key] = v
	return true
}

// checkHeldBody, set by the tests, is handed every body Hold lists and
// returns what checks, as it is released, that the body was not written
// while held. A decoded value shares a held body's bytes, and what is
// read from it is kept by it (factsOf): a body changed in place would
// change them under their holders, or leave them saying what it no longer
// does, so every route the tests serve checks it never is.
var checkHeldBody func(body []byte) (released func())

// InHeld says whether raw lies within a body Hold holds and is
// at least 1/heldShareMost of it. A value kept past its request — a
// cache's entry, a remembered signature — keeps the whole body it shares
// alive, so a small one is still copied: a kept value holds at most
// heldShareMost times its own size. The values worth sharing are the big
// ones, the messages and the long turns, which each reader copied whole.
func InHeld(raw []byte) bool {
	l := heldBodies.list.Load()
	if l == nil || len(raw) == 0 {
		return false
	}
	p := uintptr(unsafe.Pointer(unsafe.SliceData(raw)))
	for _, b := range *l {
		s := uintptr(unsafe.Pointer(unsafe.SliceData(b)))
		if p >= s && p+uintptr(len(raw)) <= s+uintptr(len(b)) {
			return len(raw)*heldShareMost >= len(b)
		}
	}
	return false
}

// heldLongOf is what LongBody finds of data when data is a body being
// served (Hold), whole, and whether it is one. A held body is not
// written while held, so it is known again by where it is, not by a hash
// of all its bytes: each of the dozen decodes a request went through
// summed its whole body, a twentieth of the gateway's CPU on long Codex
// requests (#4371). What is found is kept until the body is released.
func heldLongOf(data []byte) (LongFacts, bool) {
	key := unsafe.SliceData(data)
	heldBodies.Lock()
	e, ok := heldBodies.long[key]
	heldBodies.Unlock()
	if ok && e.N == len(data) {
		return e, true
	}
	l := heldBodies.list.Load()
	if l == nil || !slices.ContainsFunc(*l, func(b []byte) bool { return unsafe.SliceData(b) == key && len(b) == len(data) }) {
		return LongFacts{}, false
	}
	e = LongFacts{N: len(data)}
	if f := ValidScanned.Load(); f != nil {
		(*f)(data)
	}
	if e.Valid = Check(data); e.Valid {
		if raw := Trim(data); raw[0] == '{' {
			if f := TopSplit.Load(); f != nil {
				(*f)(data)
			}
			e.Members = []Span{}
			EachMemberAt(raw, func(k0, k1, v0, v1 int) bool {
				e.Members = append(e.Members, Span{k0, k1, v0, v1})
				return true
			})
		}
	}
	heldBodies.Lock()
	defer heldBodies.Unlock()
	// only while body is held: one released may be freed, and its memory
	// given to another body that would read as this one (factsOf)
	if l := heldBodies.list.Load(); l != nil && slices.ContainsFunc(*l, func(b []byte) bool { return unsafe.SliceData(b) == key && len(b) == len(data) }) {
		if heldBodies.long == nil {
			heldBodies.long = map[*byte]LongFacts{}
		}
		heldBodies.long[key] = e
	}
	return e, true
}

// heldMember is whether data is the whole value of a top-level member of a
// body being served that heldLongOf found valid: a part of a valid value
// split at its members is valid itself, so it is not checked byte by byte
// again. A request's conversation (a Responses request's input, a chat's
// messages) is decoded alone by each of its readers, and the first decode
// of each, as a value of its own, checked all of it again: two readers at
// once (the prompt's, the folder's) each did, before the hash memo knew
// it. A 516 MB Codex turn of generated images was checked three times over
// before routing, past the 30s magpie gives its own work there under
// -race on a loaded CI machine (#5281).
func heldMember(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	p := uintptr(unsafe.Pointer(unsafe.SliceData(data)))
	l := heldBodies.list.Load()
	if l == nil {
		return false
	}
	heldBodies.Lock()
	defer heldBodies.Unlock()
	for _, b := range *l {
		e, ok := heldBodies.long[unsafe.SliceData(b)]
		if !ok || !e.Valid || e.N != len(b) || len(e.Members) == 0 {
			continue
		}
		raw := Trim(b)
		start := uintptr(unsafe.Pointer(unsafe.SliceData(raw)))
		if p < start || p+uintptr(len(data)) > start+uintptr(len(raw)) {
			continue
		}
		off := int(p - start)
		i, found := slices.BinarySearchFunc(e.Members, off, func(m Span, off int) int { return m.V0 - off })
		return found && e.Members[i].V1-e.Members[i].V0 == len(data)
	}
	return false
}
