package claude

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/bridge/bridgesid"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
)

// ShelfMost is how many saved sessions the shelf keeps, the longest
// waiting let go first: each is a file of its conversation.
const ShelfMost = 64

// OneOffShelfMost is how many of them may be one-off asks' (OneOff),
// which go before any conversation's.
const OneOffShelfMost = 16

// SavedSession is the saved Claude Code session of a run let go past
// IdleMost or stopped in its turn. Its conversation's next turn resumes it,
// told only the messages since, so Anthropic is asked the conversation as
// the run would have asked it, a prefix it has cached; a run started anew
// is told the whole conversation in one message, and writes all of it to
// the cache again (X, AncientTwo: a Claude subscription's limits went much
// faster through magpie than in Claude Code — with more than IdleMost
// conversations going, each turn of each wrote its whole conversation).
type SavedSession struct {
	Session  string
	Sessions []string // Claude Code's project folders it is saved in
	Owner    string
	Conv     string // its conversation whatever the model (convKey)
	Key      string // where it is on the shelf (turnKey, or run:<token> at a stop)
	// behind is where the conversation's next turn comes by when the run
	// went on with a side question after its last turn (behindKey): the
	// session carries that exchange, and the next turn leaves it out, so
	// the turn that takes it resumes a copy cut before it (unshelve):
	// before the side question's own message, behindTurn, that a -p run
	// was told under magpie's uuid, or, for the interactive mode, which
	// names its messages itself, after behindLine, the reply before it
	// (as far as that reply's last line, behindMsg)
	Behind     string
	BehindTurn string
	BehindLine string
	BehindMsg  string
	// back is where a run that ended or was parked during its turn began:
	// a turn sent again after a restart is cut there and told alone
	BackKey  string
	BackLine string
	BackMsg  string
	// told is the history before its turn, and started when the run began:
	// retryBranch uses them to choose the latest matching saved turn
	Told    string
	Started time.Time
	Loose   *LooseTurn
	Tools   map[string]bool // the tools its agent was told of
	At      time.Time       // since when it waits
	// until, when set, is when it is let go, in place of IdleLongest
	// after at: a session kept past a turn refused for the account's
	// limit waits for the limit to reset (keepForReset, #6292)
	Until time.Time
	Timer *time.Timer
	Since []ir.Message // the turn's messages, once unshelved
	// cut, for a branch of a live run's session (branch), is the line it
	// is cut after: the run that takes it resumes a copy of the session
	// as far as that line (CutSession), and the file stays the run's
	Cut string
	// cutBefore: cut before that line, not after it: the reply's words
	// stay and its calls go (a side request that dropped them, #6128)
	CutBefore bool
	// cutCalls: the cut is before the line of these tool calls, found by
	// their ids, when the line's uuid isn't known yet (#6128).
	CutCalls []string
	// tui: the session was made by Claude Code's interactive mode; a
	// branch of it is too, where it can be (claudePrint)
	TUI bool
	// appended: its run had the caller's instructions after Claude Code's
	// system prompt (appendsPrompt), which the session doesn't keep: the
	// run that resumes it is given them so again
	Appended bool
	// OneOff: its run was a one-off ask's (shelveOneOff), likely never
	// followed: it is let go before a conversation's (trimShelf)
	OneOff bool

	// CachePrefix is the marks, and the cache lifetime, of the run whose
	// session this is: the run that goes on from it keeps both. Every
	// SavedSession is given its run's, a branch's too: one without it ran
	// an hour's cache under a 5m pick (linkaww)
	CachePrefix CachePrefix
	// lean: its run had leanSystem as its system prompt; a branch is cut
	// only for a request asked the same way, as of a live run
	Lean bool
	// unpasted: a branch (branch, retryBranch, turnBranch) of a claude -p run started
	// for a message the interactive mode didn't take (keepsPrint): its
	// run is -p too, as that run's next turns are (#7616)
	Unpasted bool

	Mu   sync.Mutex
	Gone bool // taken by a run, or discarded
	// lines is its run's call lines that its session has (run.lines,
	// lineSeq the run's count of them): a request that answers calls the
	// run made before it was let go is branched off the session at their
	// line (branch), and the run that goes on from the session keeps them
	// as its own. Without them, a /compact after a restart, whose last
	// reply's calls the run made before it, found no run that made them,
	// and a new Claude Code was told the whole conversation (KiKu_jiang
	// on X: 171.5k written to the cache, 15.5% read). Never changed in
	// place: replaced whole, under mu.
	Lines   map[string]CallLine
	LineSeq int
}

// NewestLines is lines, the most newest of them by their place (seq),
// copied: nil when there are none.
func NewestLines(lines map[string]CallLine, most int) map[string]CallLine {
	if len(lines) == 0 {
		return nil
	}
	ids := slices.Collect(maps.Keys(lines))
	if len(ids) > most {
		slices.SortFunc(ids, func(a, b string) int { return lines[b].Seq - lines[a].Seq })
		ids = ids[:most]
	}
	out := make(map[string]CallLine, len(ids))
	for _, id := range ids {
		out[id] = lines[id]
	}
	return out
}

// LinesIn is the call lines whose line session sid has, in whichever of
// dirs holds it: a copy cut before a call's line can't be cut at it. nil
// when the file can't be read: what it has is unknown.
func LinesIn(lines map[string]CallLine, dirs []string, sid string) map[string]CallLine {
	if len(lines) == 0 || sid == "" {
		return nil
	}
	for _, dir := range dirs {
		b, err := os.ReadFile(filepath.Join(dir, sid+".jsonl"))
		if err != nil {
			continue
		}
		out := map[string]CallLine{}
		for id, l := range lines {
			if l.UUID != "" && bytes.Contains(b, []byte(`"uuid":"`+l.UUID+`"`)) {
				out[id] = l
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	}
	return nil
}

// SavedLines is s's call lines, and the run's count of them.
func (s *SavedSession) SavedLines() (map[string]CallLine, int) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	return s.Lines, s.LineSeq
}

// Expires is when s is let go: until when set, else IdleLongest after it
// began to wait, as its run would have been.
func (s *SavedSession) Expires() time.Time {
	if !s.Until.IsZero() {
		return s.Until
	}
	return s.At.Add(IdleLongest)
}

// CutBehind makes the shelved session s a copy of itself cut before the
// side question its run answered after the conversation's last turn
// (behind), and removes the file it was: resumed whole, Claude Code would
// go on with the side question's exchange as the conversation's, which
// the client never had (#4914). false when the session can't be cut.
func (s *SavedSession) CutBehind() bool {
	var cut string
	var err error
	if s.BehindLine != "" || s.BehindMsg != "" {
		cut, err = CutReply(s.Sessions, s.Session, s.BehindLine, s.BehindMsg)
	} else {
		cut, err = CutSessionBefore(s.Sessions, s.Session, s.BehindTurn)
	}
	if err != nil {
		log.Printf("claude: a saved session couldn't be cut before the side question its run answered (%v); a new Claude Code is told the whole conversation", err)
		return false
	}
	RemoveSession(s.Sessions, s.Session)
	lines, _ := s.SavedLines()
	lines = LinesIn(lines, s.Sessions, cut) // the side question's own were cut off
	s.Mu.Lock()
	s.Session, s.Lines = cut, lines
	s.Mu.Unlock()
	return true
}

// CutWait is how long CutSession waits for the line it cuts after to be
// in the session's file: Claude Code tells a reply on its output as it
// writes it to the file.
var CutWait = 2 * time.Second

// CutSession copies session sid, from whichever of dirs has it, as far as
// its line uuid, to a session of a new id beside it, and says the id:
// Claude Code resumes the copy as the conversation stood after that line,
// in either mode, and reads it from Anthropic's cache as the run asked it
// (Claude Code 2.1.316: 14 tokens written). Each line is the session's
// as written, its sessionId the copy's. An error when the line isn't
// there within CutWait.
func CutSession(dirs []string, sid, uuid string) (string, error) {
	return cutSessionAt(dirs, sid, uuid, cutAfter)
}

// cutSessionAt is CutSession as far as where at says in the session's
// lines, uuid's line found by mark.
func cutSessionAt(dirs []string, sid, uuid string, at func(b, mark []byte, uuid string) int) (string, error) {
	if uuid == "" {
		return "", errors.New("no session to cut")
	}
	mark := []byte(`"uuid":"` + uuid + `"`)
	return CutSessionWhere(dirs, sid, "line "+uuid, func(b []byte, _ bool) int { return at(b, mark, uuid) })
}

// CutReply is CutSession as far as the last line of the reply msg, the
// message whose line uuid is or one after it: the conversation as it
// stood before the side question asked after that reply. The interactive
// mode tells a reply's lines only after its stream ended, so the line the
// run had heard last as the side question began may be one before the
// reply (its tool call, before the result and the reply's words): cut
// there, the conversation went on with a call Claude Code took as
// interrupted (sleepy_shibe). A run's first reply may have no line heard
// at all, uuid empty, and is cut by msg alone. Lines of msg come before
// the side question's, which the run was told after the reply; they are
// waited for as long as a line is (CutWait), as an earlier line found
// first would cut the reply off. With no msg, or none of its lines in the
// session by then, the cut is after uuid's line.
func CutReply(dirs []string, sid, uuid, msg string) (string, error) {
	if msg == "" {
		return CutSession(dirs, sid, uuid)
	}
	mark := []byte(`"uuid":"` + uuid + `"`)
	return CutSessionWhere(dirs, sid, "reply "+msg, func(b []byte, last bool) int {
		if end := CutAfterReply(b, msg, false); end > 0 {
			return end
		}
		if !last || uuid == "" {
			return -1
		}
		return cutAfter(b, mark, uuid)
	})
}

// CutAfterReply is where in a session's lines b the last whole assistant
// line of message msg ends, -1 when none is there.
func CutAfterReply(b []byte, msg string, completed bool) int {
	mark := []byte(`"id":"` + msg + `"`)
	end := -1
	for at := 0; at < len(b); {
		nl := bytes.IndexByte(b[at:], '\n')
		if nl < 0 {
			break
		}
		line := b[at : at+nl]
		at += nl + 1
		if !fastjson.BodyHasBytes(line, mark) {
			continue
		}
		var l struct {
			Type        string `json:"type"`
			IsSidechain bool   `json:"isSidechain"`
			Message     struct {
				ID   string `json:"id"`
				Stop string `json:"stop_reason"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &l) == nil && l.Type == "assistant" && !l.IsSidechain && l.Message.ID == msg && (!completed || l.Message.Stop == "end_turn") {
			end = at
		}
	}
	return end
}

// CutSessionBefore is CutSession as far as the line before uuid's: the
// session as it stood before that message was told.
func CutSessionBefore(dirs []string, sid, uuid string) (string, error) {
	return cutSessionAt(dirs, sid, uuid, cutBefore)
}

// CutSessionBeforeCalls is CutSession as far as the line before the first
// assistant line that calls one of ids, the calls a run's reply made that
// its line uuid isn't known for (#6128). Claude Code writes that line late,
// after its tool ran: asked again until CutWait is over, then, with the
// line not there, the session as it stands is what came before the calls.
func CutSessionBeforeCalls(dirs []string, sid string, ids []string) (string, error) {
	if len(ids) == 0 {
		return "", errors.New("no session to cut")
	}
	return CutSessionWhere(dirs, sid, "calls "+strings.Join(ids, ","), func(b []byte, last bool) int {
		if end := cutBeforeCalls(b, ids); end >= 0 {
			return end
		}
		if last {
			return len(b)
		}
		return -1
	})
}

// cutBeforeCalls is where in a session's lines b the first whole assistant
// line calling one of ids begins, -1 when none is there; a line with no
// newline yet is not whole.
func cutBeforeCalls(b []byte, ids []string) int {
	for at := 0; at < len(b); {
		nl := bytes.IndexByte(b[at:], '\n')
		if nl < 0 {
			break
		}
		line := b[at : at+nl]
		start := at
		at += nl + 1
		for _, id := range ids {
			if fastjson.BodyHas(line, `"id":"`+id+`"`) {
				return start
			}
		}
	}
	return -1
}

// CutSessionWhere copies session sid as far as the place at finds in its
// lines (> 0), asked again until CutWait is over; last is the final ask.
// what is what it looks for, as an error says.
func CutSessionWhere(dirs []string, sid, what string, at func(b []byte, last bool) int) (string, error) {
	if sid == "" || strings.ContainsAny(sid, `/\`) || strings.Contains(sid, "..") {
		return "", errors.New("no session to cut")
	}
	for deadline := time.Now().Add(CutWait); ; time.Sleep(20 * time.Millisecond) {
		last := time.Now().After(deadline)
		for _, dir := range dirs {
			b, err := os.ReadFile(filepath.Join(dir, sid+".jsonl"))
			if err != nil {
				continue
			}
			end := at(b, last)
			if end <= 0 {
				continue
			}
			id := bridgesid.New() // the copy is the bridge's too
			lines := bytes.ReplaceAll(b[:end], []byte(`"sessionId":"`+sid+`"`), []byte(`"sessionId":"`+id+`"`))
			// a name no one has: nothing reads it before the run starts
			path := filepath.Join(dir, id+".jsonl")
			if err := os.WriteFile(path, lines, 0o600); err != nil {
				_ = os.Remove(path)
				return "", err
			}
			return id, nil
		}
		if last {
			return "", fmt.Errorf("%s isn't in session %s", what, sid)
		}
	}
}

// cutAfter is where in a session's lines b the whole line whose uuid is
// uuid ends, -1 when none does yet; mark is its uuid as a line writes it.
// A line half written is no line.
func cutAfter(b, mark []byte, uuid string) int {
	for at := 0; at < len(b); {
		nl := bytes.IndexByte(b[at:], '\n')
		if nl < 0 {
			return -1
		}
		line := b[at : at+nl]
		at += nl + 1
		if !fastjson.BodyHasBytes(line, mark) {
			continue
		}
		var l struct {
			UUID string `json:"uuid"`
		}
		if json.Unmarshal(line, &l) == nil && l.UUID == uuid {
			return at
		}
	}
	return -1
}

// cutBefore is where in a session's lines b the whole line whose uuid is
// uuid begins, -1 when none is there yet.
func cutBefore(b, mark []byte, uuid string) int {
	end := cutAfter(b, mark, uuid)
	if end < 0 {
		return -1
	}
	return bytes.LastIndexByte(b[:end-1], '\n') + 1
}

// Saved says its session's file is still there.
func (s *SavedSession) Saved() bool {
	for _, dir := range s.Sessions {
		if _, err := os.Stat(filepath.Join(dir, s.Session+".jsonl")); err == nil {
			return true
		}
	}
	return false
}

// Size is how long its session's file is, 0 when it isn't there.
func (s *SavedSession) Size() int64 {
	for _, dir := range s.Sessions {
		if fi, err := os.Stat(filepath.Join(dir, s.Session+".jsonl")); err == nil {
			return fi.Size()
		}
	}
	return 0
}

// Taken hands the session to the run that goes on with it.
func (s *SavedSession) Taken() {
	s.Mu.Lock()
	s.Gone = true
	s.Mu.Unlock()
}

// Discard removes the session's files, unless a run took it.
func (s *SavedSession) Discard() {
	s.Mu.Lock()
	gone := s.Gone
	s.Gone = true
	s.Mu.Unlock()
	if s.Timer != nil {
		s.Timer.Stop()
	}
	if !gone {
		RemoveSession(s.Sessions, s.Session)
	}
}
