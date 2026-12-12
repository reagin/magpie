package store

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/yetone/magpie/internal/settings"
)

// Settled is the decision SettleReads made this run, so a fresh install
// that couldn't save it (settings.json unreadable) still reads nothing,
// and the listings don't write settings.json again and again.
var Settled struct {
	sync.Mutex
	R    *settings.SessionReads
	Done bool
}

// ReadsAllInTests: in a test binary an install nothing settled reads every
// agent, as before, and SettleReads writes nothing to settings.json; the
// tests of the gate turn it off.
var ReadsAllInTests = testing.Testing()

// Reads is whether magpie may read agent's own session files.
func Reads(agent string) bool {
	return CurrentReads().Reads(agent)
}

// readsNone is the answer while OwnOff holds: no agent's files are read.
var readsNone = &settings.SessionReads{Asked: true}

// OwnOff, when set and true, is gateway mode on magpie web's page
// (gui.gatewayMode; paultian on Discord): the page lists what came
// through this gateway from other computers, never this computer's own
// agents' session files, so no agent's files are read, whatever
// SessionReads says. Gateway-recorded sessions (the usage ledger and the
// gateway's own store) are not behind this gate and still show. It is
// asked on every Reads, so it must be cheap.
var OwnOff atomic.Pointer[func() bool]

// IsOwnOff is whether OwnOff is set and says so.
func IsOwnOff() bool {
	f := OwnOff.Load()
	return f != nil && (*f)()
}

func CurrentReads() *settings.SessionReads {
	if IsOwnOff() {
		return readsNone
	}
	if r := settings.Shared().SessionReads; r != nil {
		return r
	}
	if ReadsAllInTests {
		return &settings.SessionReads{Asked: true, All: true}
	}
	return SettleReads()
}

// SettleReads decides, once, what an install with no SessionReads reads:
// one that already read sessions (its sessions cache or call cache is
// there) keeps reading every agent; a fresh one reads none until asked.
// The decision is saved, so a cache written later can't turn a fresh
// install into one that reads everything. A value already saved is kept.
func SettleReads() *settings.SessionReads {
	if r := settings.Shared().SessionReads; r != nil {
		return r
	}
	if ReadsAllInTests {
		return &settings.SessionReads{Asked: true, All: true}
	}
	Settled.Lock()
	defer Settled.Unlock()
	if Settled.Done {
		return Settled.R
	}
	r := &settings.SessionReads{}
	if readBefore() {
		r = &settings.SessionReads{Asked: true, All: true}
	}
	var saved *settings.SessionReads
	err := settings.SetSessionReads(func(cur *settings.SessionReads) *settings.SessionReads {
		if cur != nil {
			saved = cur
			return cur
		}
		return r
	})
	if saved != nil {
		r = saved
	}
	if err != nil {
		// not saved: decided for this run only; an unreadable
		// settings.json is not a reason to read more
		r = &settings.SessionReads{}
	}
	Settled.R, Settled.Done = r, true
	return r
}

// readBefore is whether this install read sessions before SessionReads
// existed: it kept a sessions cache, or a call cache of any version.
func readBefore() bool {
	if _, err := os.Stat(CachePath()); err == nil {
		return true
	}
	m, _ := filepath.Glob(filepath.Join(filepath.Dir(CachePath()), "calls-v*"))
	return len(m) > 0
}
