package store

import (
	"bufio"
	"bytes"
	"cmp"
	"errors"
	"io"
	"maps"
	"os"
	pathpkg "path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/klauspost/compress/zstd"

	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/settings"
)

// Tokens is a count of tokens. Input excludes what was read from cache.
type Tokens struct {
	Input      int `json:"input"`
	Output     int `json:"output"`
	CacheRead  int `json:"cache_read"`
	CacheWrite int `json:"cache_write"`
	// CacheWrite1h is how many of CacheWrite were written to be kept for an
	// hour, where the agent says (Claude Code's cache_creation)
	CacheWrite1h int `json:"cache_write_1h,omitempty"`
}

func (t *Tokens) Add(u Tokens) {
	t.Input += u.Input
	t.Output += u.Output
	t.CacheRead += u.CacheRead
	t.CacheWrite += u.CacheWrite
	t.CacheWrite1h += u.CacheWrite1h
}

func (t *Tokens) Sub(u Tokens) {
	t.Input -= u.Input
	t.Output -= u.Output
	t.CacheRead -= u.CacheRead
	t.CacheWrite -= u.CacheWrite
	t.CacheWrite1h -= u.CacheWrite1h
}

func (t Tokens) Zero() bool { return t == Tokens{} }

// Model is one model's share of a session.
type Model struct {
	Model string `json:"model"`
	Tokens
	Cost   float64 `json:"cost"`
	Priced bool    `json:"priced"`
}

// ModelEffort is one model and reasoning effort's share of a session.
type ModelEffort struct {
	Model  string `json:"model"`
	Effort string `json:"effort"`
	Tokens
	Reasoning int     `json:"reasoning"`
	Cost      float64 `json:"cost"`
	Priced    bool    `json:"priced"`
}

// CodexIdentity is a Codex thread's confirmed role and parent chain.
type CodexIdentity struct {
	ID            string `json:"id"`
	Role          string `json:"role"`
	ParentSession string `json:"parent_session,omitempty"`
	RootSession   string `json:"root_session,omitempty"`
}

// Session is one agent session.
type Session struct {
	ReadOnly bool `json:"read_only,omitempty"`
	// Gateway: seen only through magpie's gateway, with no file of the
	// agent's on this computer (external.go)
	Gateway       bool          `json:"gateway,omitempty"`
	Agent         string        `json:"agent"` // magpie agent id: claude, codex, opencode, pi, omp, zcode, dsh, cline, qoder, qoder-cn, grok, workbuddy, workbuddy-ai, codebuddy, droid, cursor, hermes, alma, openmausbot, catpaw, liveagent, kimi, agy, dim, devin
	ID            string        `json:"id"`
	Cwd           string        `json:"cwd"`
	Title         string        `json:"title"` // the name it was given, else the agent's own title, else the first prompt
	Nickname      string        `json:"nickname,omitempty"`
	Start         time.Time     `json:"start"`
	Last          time.Time     `json:"last"`
	Role          string        `json:"role,omitempty"`
	ParentSession string        `json:"parent_session,omitempty"`
	RootSession   string        `json:"root_session,omitempty"`
	ModelEffort   []ModelEffort `json:"model_effort,omitempty"`
	Models        []Model       `json:"models"`
	Tokens
	Cost     float64 `json:"cost"`     // USD at the effective price, for the priced models
	Unpriced int     `json:"unpriced"` // models that spent tokens but have no known price
	Resume   string  `json:"resume"`   // the command that picks the session up again
	Path     string  `json:"path"`     // its (main) file
	// App is the agent the session ran in when it isn't the one whose files
	// hold it: claude-desktop for a Claude Code session Claude Desktop's Code
	// tab ran (its entrypoint, desktopEntrypoint). Usage counts the session
	// under App; the key, resume and transcript stay Agent's.
	App string `json:"app,omitempty"`
	// Carry are the other agents that can carry the session on, reading its
	// file as it is (carry.go)
	Carry []Carry `json:"carry,omitempty"`
	// Transcript says its conversation can be read (TranscriptOf)
	Transcript bool `json:"transcript,omitempty"`
	// Subagents are the conversations its agent started inside it, each
	// read with SubagentTranscript (subagents.go)
	Subagents []Subagent `json:"subagents,omitempty"`
	// Whole is the session summed with its subagents that are sessions of
	// their own (Codex's threads), set by a listing on one that has some
	// (whole.go). Tokens, Cost and Models above stay the session's own.
	Whole *Whole `json:"whole,omitempty"`
	// WSL is the WSL distro the session ran in, its files read through
	// \\wsl.localhost (see wsl.go); "" for this computer's own
	WSL string `json:"wsl,omitempty"`
	// Convs are the ids magpie's gateway keys the session's requests by
	// when they carry no session id of their own (dshConvs)
	Convs []string `json:"-"`
	// ResponseIDs are the ids of the replies the session's own requests
	// got, as the gateway wrote them on its routes and the agent kept them
	// with the reply (dsh's replay state): a fork's inherited replies are
	// its source's, and are not counted here (Route.ResponseID)
	ResponseIDs []string `json:"-"`
	// ForkOf is the session a dsh fork was seeded from (its header's
	// parentSession, isSeeded): the fork's requests open as that one's do,
	// so a reply id that names the fork is taken over the opening only for
	// a fork of the opening's session (gui's ownerOf)
	ForkOf string `json:"-"`
	// SeedConvs are the conversation ids the fork's copied events opened
	// (dshConvs), which its seed's end takes off Convs: the source's
	// opening is what a fork and its source share, and dsh's current
	// forks write no parentSession to say so, so this is how the fork's
	// own replies are known to belong to a fork of that opening
	// (gui's ownerOf)
	SeedConvs []string `json:"-"`
	// TurnConvs are the ids of its newest turn's user messages, one
	// spelling each and the newest dshTurnKept at most: a request still
	// answering has no reply id yet, and the messages it carried — in
	// this session's file before it went out — say which branch it is of
	// (gui's ownerLast)
	TurnConvs []string `json:"-"`
	// Copies are the ids of the sessions that are copies of its
	// conversation, not listed apart from it (ccCopies)
	Copies []string `json:"-"`
	// Subs are the ids its subagents' and advisor's own files name
	// themselves by (omp), each one the session its requests tell the
	// gateway, while their tokens are counted in this session (subIDs)
	Subs []string `json:"-"`
	// BranchOf is the main file of the session a Claude-format session
	// is a branch of (ccFamily): it is listed under that one, and read
	// from that one's start up to where it went its own way
	BranchOf string `json:"-"`
}

// State is what one file's parse has come to, enough to read on from Off.
type State struct {
	// the agent whose file it is, for its parseVersions
	Agent     string            `json:"agent,omitempty"`
	Codex     *CodexUsageState  `json:"-"`
	ParsePath string            `json:"-"` // the file read: a Codex fork's parent, a Pi subagent's lead (piLeadID)
	Claude    *ClaudeUsageState `json:"claude,omitempty"`
	Head      Digest            `json:"head,omitzero"`
	// int32 beside CdRead: the head is headLen bytes at most, and the 8 bytes
	// it saves take a state from the 448-byte size class to 416 (#2278)
	HeadSize int32 `json:"head_size,omitempty"`
	// Claude Code: parsed by a magpie that reads /cd's relocated lines
	// (ccRelocated), so Cwd is the folder the session was last moved to
	CdRead        bool           `json:"cd_read,omitempty"`
	ContentHash   Digest         `json:"content_hash,omitzero"`
	Size          int64          `json:"size"`
	Mod           int64          `json:"mod"` // unix nanoseconds
	Off           int64          `json:"off"` // after the last whole line read
	ID            string         `json:"id,omitempty"`
	CodexIdentity *CodexIdentity `json:"codex_identity,omitempty"`
	Cwd           string         `json:"cwd,omitempty"`
	Title         string         `json:"title,omitempty"`
	Start         time.Time      `json:"start"`
	Last          time.Time      `json:"last"`
	Models        Named[Tokens]  `json:"models,omitempty"`
	// Days is Models again, split by the local date each message was
	// written on: a session that runs past midnight counts on both days.
	Days Named[*Day] `json:"days,omitempty"`
	// Claude Code: the entrypoint its first line naming one says, which
	// tells a session Claude Desktop's Code tab ran (desktopEntrypoint)
	Entry string `json:"entry,omitempty"`
	// Claude Code: the message last counted, whose later lines repeat it,
	// and the day it was counted on
	Msg      string `json:"msg,omitempty"`
	MsgModel string `json:"msg_model,omitempty"`
	MsgUse   Tokens `json:"msg_use"`
	MsgDay   string `json:"msg_day,omitempty"`
	// Codex: the model in use, and its running total (input with cache) last seen
	Model string  `json:"model,omitempty"`
	Total *Tokens `json:"total,omitempty"`
	// Codex: the model_provider its session_meta names (codex_provider.go)
	Provider string `json:"provider,omitempty"`
	// what few files have, nil for a file with none of it (StateMore)
	*StateMore
}

// StateMore is what only some files' state has. A history's every file is
// kept parsed, and these fields were ~330 of each state's 760 bytes, held
// empty by nearly all of them: ~6 MB of 18k files' states (#2278). It is
// embedded so the cache's JSON keeps its keys; a read through a state goes
// through more() and a write through own(), as a nil one has no fields.
type StateMore struct {
	DBRevision            string            `json:"db_revision,omitempty"`
	CodexIdentityConflict bool              `json:"codex_identity_conflict,omitempty"`
	CodexNickname         string            `json:"codex_nickname,omitempty"`
	CodexSpawnNames       map[string]string `json:"codex_spawn_names,omitempty"`
	CodexSpawnConflicts   map[string]bool   `json:"codex_spawn_conflicts,omitempty"`
	CodexAgentIDs         map[string]string `json:"codex_agent_ids,omitempty"`
	CodexAgentConflicts   map[string]bool   `json:"codex_agent_conflicts,omitempty"`
	Named                 string            `json:"named,omitempty"`  // the agent's own title for it
	Custom                string            `json:"custom,omitempty"` // the name the user gave it
	First                 string            `json:"first,omitempty"`  // the first message, when no prompt looked typed
	Convs                 []string          `json:"convs,omitempty"`  // the gateway's ids for its requests (dshConvs)
	// Claude Code subagent: what it was asked (its first user line, as
	// ccTask reads it), and the agent-<id>.meta.json beside it. Kept with
	// the file's state, so a restart opens neither again for each of
	// thousands of subagent files (shangyuan0818 on X).
	Task     string     `json:"task,omitempty"`
	TaskRead bool       `json:"task_read,omitempty"`
	SubMeta  *CCSubMeta `json:"sub_meta,omitempty"`
	// Claude Code: before a fork subagent's first prompt, where its
	// assistant messages copy the parent's reply (fork-context-ref)
	ForkHead bool `json:"fork_head,omitempty"`
	// ResponseIDs are the ids of the replies its own requests got, as the
	// gateway wrote them on its routes and the agent kept them with the
	// reply (dsh's replay state): they name a request after the fact, where
	// a conversation id is only its opening (Route.ResponseID)
	ResponseIDs []string `json:"response_ids,omitempty"`
	// SeedConvs are the conversation ids a fork's copied events opened
	// (dshConvs), kept when its seed's end takes them off Convs: the
	// opening a fork and its source share is the source's, and this is
	// the fork's own record that it came from that opening (ownerSeed)
	SeedConvs []string `json:"seed_convs,omitempty"`
	// TurnConvs are the ids of its newest turn's user messages (the first
	// of dshConvs each, the newest dshTurnKept), reset at the turn's start
	// and not kept from a fork's seed (gui's ownerLast)
	TurnConvs []string `json:"turn_convs,omitempty"`
	// Claude Code: the uuids of the first and the last message of the
	// file's own conversation (ccLink)
	Root string `json:"root,omitempty"`
	Leaf string `json:"leaf,omitempty"`
	// Claude Code: the uuids of the summaries its compactions (/compact,
	// /rewind's summarize) left in the file. A copy made after one starts
	// with that summary, so its Root is one of these (ccCopies).
	Compacts []string `json:"compacts,omitempty"`
	// Pi: in a forked session, the time it was forked; the lines before
	// it are the copy of the session it was forked from
	Since time.Time `json:"since,omitzero"`
	// Grok Build: where its updates were read to, and what the read
	// carries on with
	Grok *GrokCarry `json:"grok,omitempty"`
	// Droid: where its transcript was read to, and what the read carries
	// on with
	Droid *DroidCarry `json:"droid,omitempty"`
	// Kimi Code: where its wire file was read to, and what the read
	// carries on with
	Kimi *KimiCarry `json:"kimi,omitempty"`
	// agy: where its transcript was read to, and what the read carries on
	// with
	Agy *AgyCarry `json:"agy,omitempty"`
	// dsh: where its file was read to, and its header
	Dsh *DshCarry `json:"dsh,omitempty"`
	// Cline: the messages file its counts were read from
	Cline *ClineCarry `json:"cline,omitempty"`
	// WorkBuddy: the time of the reply Msg counted, to take back its
	// share in peak hours with it (useAt)
	MsgAt time.Time `json:"msg_at,omitzero"`
	// Antigravity: the response ids and usage that other databases may copy.
	AntigravityCalls []AgAppUsage `json:"antigravity_calls,omitempty"`
}

// NoMore is what more gives for a state with none: read, never written.
var NoMore StateMore

// More is s's StateMore to read: an empty one when s has none.
func (s *State) More() *StateMore {
	if s.StateMore != nil {
		return s.StateMore
	}
	return &NoMore
}

// Own is s's StateMore to write, made when s has none.
func (s *State) Own() *StateMore {
	if s.StateMore == nil {
		s.StateMore = &StateMore{}
	}
	return s.StateMore
}

// zero: m holds nothing a state would keep (TestStateMoreZeroKnowsEveryField).
func (m *StateMore) Zero() bool {
	return m == nil || m.DBRevision == "" && !m.CodexIdentityConflict && m.CodexNickname == "" &&
		len(m.CodexSpawnNames) == 0 && len(m.CodexSpawnConflicts) == 0 && len(m.CodexAgentIDs) == 0 &&
		len(m.CodexAgentConflicts) == 0 && m.Named == "" && m.Custom == "" && m.First == "" && m.Task == "" && !m.TaskRead && m.SubMeta == nil && !m.ForkHead &&
		len(m.Convs) == 0 && len(m.ResponseIDs) == 0 && len(m.SeedConvs) == 0 && len(m.TurnConvs) == 0 &&
		m.Root == "" && m.Leaf == "" && len(m.Compacts) == 0 && m.Since.IsZero() &&
		m.Grok == nil && m.Droid == nil && m.Kimi == nil && m.Agy == nil && m.Dsh == nil && m.Cline == nil && m.MsgAt.IsZero() &&
		len(m.AntigravityCalls) == 0
}

// Day is one local date's share of a file: tokens by model, and the time
// the session was at work on it.
type Day struct {
	Models Named[Tokens] `json:"m,omitempty"`
	// Active is milliseconds of work: the gaps between one line and the
	// next, each counted when shorter than idleGap and put on the later
	// line's day. A longer pause (lunch, the night, a session picked up
	// again next week) counts nothing. A subagent's file counts none, as
	// it runs while its session's own file goes on.
	Active int64 `json:"a,omitempty"`
	// Hours is Active again, by the local hour of the day it was put on
	// (only the hours that have some, or none; 24 numbers in the cache)
	Hours Hours `json:"h,omitempty"`
	// Prompts are the messages typed in the session's own file, Replies
	// the agent's messages back (Claude Code's, Codex's, Pi's and omp's)
	Prompts int `json:"u,omitempty"`
	Replies int `json:"r,omitempty"`
	// Tools are the tool calls made, by the tool's name, and Skills the
	// skills called up, by the skill's (subagents' files included)
	Tools  Named[int] `json:"t,omitempty"`
	Skills Named[int] `json:"k,omitempty"`
	// Peaks are the share of Models spent in a Peak's hours, by peakKey:
	// only a model billed by the hour's (peak.go)
	Peaks Named[Tokens] `json:"p,omitempty"`
}

// routerSkill is the one skill magpie's skill router gives an agent
// (library.RouterSkill). Calling it up only lists the skills behind it,
// and the one the agent then reads is counted (RoutedSkill), so it isn't
// counted as a skill of its own: every routed use would be counted twice.
const routerSkill = "magpie-skills"

// RouterName is the name the user gave the router's skill in place of
// routerSkill (library's SkillRouterName, qingnianxiaozhe on X), "" for
// none: the library sets it, which sessions can't import.
var RouterName = func() string { return "" }

// IsRouterSkill is whether skill is the router's: by its default name,
// which a session from before a rename has, or the one the user gave it.
func IsRouterSkill(skill string) bool {
	if skill == "" {
		return false
	}
	return skill == routerSkill || skill == RouterName()
}

// Tool counts a call of a tool, and of a skill when it calls one up; a
// skill called up with no tool (Pi's /skill:name) has no name.
func (s *State) Tool(at time.Time, name, skill string) {
	if IsRouterSkill(skill) {
		skill = ""
	}
	if name == "" && skill == "" {
		return
	}
	d := s.Day(DateOf(at))
	if name != "" {
		*d.Tools.At(name)++
	}
	if skill != "" {
		*d.Skills.At(skill)++
	}
}

// idleGap is the longest pause between two lines still counted as work.
const idleGap = 5 * time.Minute

// DateOf is the local date of a time (in Local), "" for none.
type cachedDay struct {
	loc   *time.Location
	start int64
	end   int64
	day   string
}

var LastDate atomic.Pointer[cachedDay]

func DateOf(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	loc := Local()
	u := t.Unix()
	if c := LastDate.Load(); c != nil && c.loc == loc && u >= c.start && u < c.end {
		return c.day
	}
	lt := t.In(loc)
	y, m, d := lt.Date()
	if y < 0 || y > 9999 {
		return lt.Format(time.DateOnly)
	}
	var buf [10]byte
	buf[0] = byte('0' + (y/1000)%10)
	buf[1] = byte('0' + (y/100)%10)
	buf[2] = byte('0' + (y/10)%10)
	buf[3] = byte('0' + y%10)
	buf[4] = '-'
	buf[5] = byte('0' + m/10)
	buf[6] = byte('0' + m%10)
	buf[7] = '-'
	buf[8] = byte('0' + d/10)
	buf[9] = byte('0' + d%10)
	day := string(buf[:])
	start := time.Date(y, m, d, 0, 0, 0, 0, loc).Unix()
	end := time.Date(y, m, d+1, 0, 0, 0, 0, loc).Unix()
	if u >= start && u < end && end > start && time.Unix(start-1, 0).In(loc).Day() != d {
		LastDate.Store(&cachedDay{loc: loc, start: start, end: end, day: day})
	}
	return day
}

// LocalZone is Settings' time zone as zone last read it: own is nil when none
// is set, and the days are then the system's, time.Local as it is when
// asked (a test moves it); local is nil before the first read.
var LocalZone atomic.Pointer[struct{ own *time.Location }]

// Local is the zone this magpie's days are dates in: Settings' timeZone
// (JackyFill on X), else the system's. The setting is read again at each
// load of the cache (zone), not on each line a parse dates.
func Local() *time.Location {
	z := LocalZone.Load()
	if z == nil {
		return ZoneNow()
	}
	if z.own != nil {
		return z.own
	}
	return time.Local
}

// ZoneNow reads Settings' zone again, kept for Local, and is Local.
func ZoneNow() *time.Location {
	own := settings.OwnZone()
	LocalZone.Store(&struct{ own *time.Location }{own})
	if own != nil {
		return own
	}
	return time.Local
}

func (s *State) Day(date string) *Day {
	d := s.Days.At(date)
	if *d == nil {
		*d = &Day{}
	}
	return *d
}

// Use counts a model's tokens, spent on a date.
func (s *State) Use(date, model string, t Tokens) {
	if t.Zero() {
		return
	}
	s.Models.At(model).Add(t)
	s.Day(date).Models.At(model).Add(t)
}

// Unuse takes back what use counted.
func (s *State) Unuse(date, model string, t Tokens) {
	if i, ok := s.Models.find(model); ok {
		s.Models[i].V.Sub(t)
	}
	if d := s.Days.Of(date); d != nil {
		if i, ok := d.Models.find(model); ok {
			d.Models[i].V.Sub(t)
		}
	}
}

// Saw notes the time of a line and, in a session's own file, the work
// since the line before.
func (s *State) Saw(t time.Time, main bool) {
	if t.IsZero() {
		return
	}
	if s.Start.IsZero() || t.Before(s.Start) {
		s.Start = t
	}
	if t.After(s.Last) {
		if gap := t.Sub(s.Last); main && !s.Last.IsZero() && gap < idleGap {
			d := s.Day(DateOf(t))
			d.Active += gap.Milliseconds()
			d.Hours.Add(t.In(Local()).Hour(), gap.Milliseconds())
		}
		s.Last = t
	}
}

func (s *State) Clone() *State {
	c := *s
	c.Codex = s.Codex.Clone()
	c.Claude = s.Claude.Clone()
	c.Models = slices.Clone(s.Models)
	if s.Total != nil {
		t := *s.Total
		c.Total = &t
	}
	// its own StateMore: c := *s shares s's
	if m := s.StateMore; m != nil {
		cm := *m
		cm.Compacts = slices.Clone(m.Compacts)
		cm.Convs = slices.Clone(m.Convs)
		cm.ResponseIDs = slices.Clone(m.ResponseIDs)
		cm.SeedConvs = slices.Clone(m.SeedConvs)
		cm.TurnConvs = slices.Clone(m.TurnConvs)
		cm.AntigravityCalls = slices.Clone(m.AntigravityCalls)
		cm.CodexSpawnNames = maps.Clone(m.CodexSpawnNames)
		cm.CodexSpawnConflicts = maps.Clone(m.CodexSpawnConflicts)
		cm.CodexAgentIDs = maps.Clone(m.CodexAgentIDs)
		cm.CodexAgentConflicts = maps.Clone(m.CodexAgentConflicts)
		c.StateMore = &cm
	}
	c.Days = slices.Clone(s.Days)
	for i, e := range c.Days {
		v := e.V
		d := &Day{Active: v.Active, Models: slices.Clone(v.Models), Prompts: v.Prompts, Replies: v.Replies}
		d.Hours = slices.Clone(v.Hours)
		d.Tools, d.Skills = slices.Clone(v.Tools), slices.Clone(v.Skills)
		d.Peaks = slices.Clone(v.Peaks)
		c.Days[i].V = d
	}
	return &c
}

// File is one session file found on disk. What only some agents' files
// have is in more, so a listing of every rollout copies 96 bytes a file,
// not 232: a Sessions poll copied every agent's list of ~20k files five
// or six times over, ~50 MB a poll.
type File struct {
	Agent    string  `json:"-"`
	Key      string  `json:"-"` // agent:session id — a session may span files
	Path     string  `json:"-"`
	Size     int64   `json:"-"`
	Mod      ModTime `json:"-"`
	Main     bool    `json:"-"` // the session's own file, not a subagent's
	ReadOnly bool    `json:"-"`
	// cold: the WSL distro the file is in isn't running, and the file, as
	// last listed, is not to be opened (that would start the distro)
	Cold bool      `json:"-"`
	More *FileMore `json:"-"` // nil for a file with none of it; shared by copies
}

// ModTime is a file's modification time in unix nanoseconds, 0 for none:
// a time.Time's 24 bytes made a file 96 bytes where it is now 80, and a
// Sessions poll copies every session file's into several slices (#2278).
type ModTime int64

func ModOf(t time.Time) ModTime {
	if t.IsZero() {
		return 0
	}
	return ModTime(t.UnixNano())
}

// Time is s as os.Stat's ModTime has it, the zero time for none.
func (s ModTime) Time() time.Time {
	if s == 0 {
		return time.Time{}
	}
	return time.Unix(0, int64(s))
}

// UnixNano is Time().UnixNano(): what a parse kept of the time it was read at.
func (s ModTime) UnixNano() int64 {
	if s == 0 {
		return time.Time{}.UnixNano()
	}
	return int64(s)
}

func (s ModTime) UnixMilli() int64 { return s.Time().UnixMilli() }

func (s ModTime) IsZero() bool { return s == 0 }

func (s ModTime) After(t ModTime) bool { return s > t }

func (s ModTime) Before(t ModTime) bool { return s < t }

func (s ModTime) Equal(t ModTime) bool { return s == t }

func (s ModTime) Compare(t ModTime) int { return cmp.Compare(s, t) }

// FileMore is what a file of some agents has besides.
type FileMore struct {
	// OpenCode and ZCode: the session, and where it is kept; parent is
	// the session that started it, "" for one the user did
	SID    string  `json:"-"`
	Parent string  `json:"-"`
	Oc     OcStore `json:"-"`
	// Cline: the session's manifest, beside its messages; Grok Build: its
	// summary.json, beside its updates; Droid: its settings, beside its
	// transcript
	Manifest string    `json:"-"`
	Hermes   *HermesDB `json:"-"`
	// Alma: its database, and what tells the chat's rows changed
	Alma *AlmaStore `json:"-"`
	// OpenMausBot: its database, bots and usage rows
	Omb *OmbStore `json:"-"`
	// CatPaw: its database, and the conversation's title and folder
	Catpaw *CatpawConv `json:"-"`
	Dim    *DimSession `json:"-"`
	Rev    string      `json:"-"`
	// agy: what conversation_summaries.db says of the conversation
	Agy *AgySummary `json:"-"`
	// Antigravity: the usage attributed to this database for this listing.
	AntigravityUsage *State            `json:"-"`
	Editor           *CursorEditorMeta `json:"-"`
	// loose: a Cursor editor transcript whose chat Cursor's editor keeps
	// no longer, read from a store that could be read (or none)
	Loose bool `json:"-"`
	// wsl: the WSL distro whose home it is in
	Wsl string `json:"-"`
}

// M is what more holds, or none of it. It is a copy: a write goes through w.
func (f File) M() FileMore {
	if f.More == nil {
		return FileMore{}
	}
	return *f.More
}

// W is f's own more to write: copies of f share it, so it is copied first.
func (f *File) W() *FileMore {
	m := f.M()
	f.More = &m
	return f.More
}

func Stat(f *File) bool {
	fi, err := os.Stat(f.Path)
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	f.Size, f.Mod = fi.Size(), ModOf(fi.ModTime())
	return true
}

// rollout-2026-09-20T15-48-28-<thread id>[_<segment>].jsonl, and .jsonl.zst
// once the Codex app's "compress local chat history" has packed an older one
var RolloutName = lazyre.New(`^rollout-\d{4}-\d{2}-\d{2}T\d{2}-\d{2}-\d{2}-([0-9A-Za-z-]+?)(?:_[0-9A-Za-z-]+)?\.jsonl(?:\.zst)?$`)

// ZstSuffix ends a rollout the Codex app has compressed.
const ZstSuffix = ".zst"

var (
	// ChangeMu keeps the reads of the sessions apart from the changes made
	// to their files (Delete, a provider move, a project relocation): a
	// read takes it shared, so reads never wait on one another, and a
	// change alone. The store handles they share live as long as their last
	// user (useDBs), not as long as the read that opened them.
	ChangeMu sync.RWMutex
	Mu       sync.Mutex
	Cache    map[string]*State // path → parse
	// Parsing holds the files a refresh is reading now, each closed when
	// its parse is in the cache: another reader serves the parse kept of
	// such a file rather than reading it a second time, and waits only for
	// one it has no parse of yet (#2776: the start's warm-up held every
	// page for its whole read)
	Parsing         = map[string]chan struct{}{}
	Loaded          bool
	CacheGeneration uint64
	// the zone the parses in memory date their days in
	CacheZone string
)

// Packed says whether a session file is compressed: a Codex rollout the
// Codex app has packed (.zst), a dsh session (.zstd). A packed rollout is
// written whole, so it is read whole again whenever it changes.
func Packed(path string) bool {
	return strings.HasSuffix(path, ZstSuffix) || strings.HasSuffix(path, ".zstd")
}

// OpenLines opens a session file to read its lines, a packed one decompressed.
func OpenLines(path string) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if err != nil || !Packed(path) {
		return f, err
	}
	d, ok := streamShelf.Take(nil)
	if !ok {
		d = streams.Get().(*zstd.Decoder)
	}
	if err := d.Reset(f); err != nil {
		f.Close()
		return nil, err
	}
	return &zstdFile{d: d, f: f}, nil
}

// streams holds decoders between packed reads. A decoder made for each
// read allocated its window (a packed rollout's is 2 MiB, held in 3 MiB at
// low memory) and its block buffers every time: 75 GB of a live magpie's
// first read of 11,591 rollouts. One kept here keeps them, and is let go
// with the pool's other idle ones by the garbage collector. streamShelf
// keeps a few first, across collections.
var streamShelf Shelf[*zstd.Decoder]

var streams = sync.Pool{New: func() any {
	d, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true))
	if err != nil {
		panic(err) // only for options it doesn't know
	}
	return d
}}

// zstdFile is a packed file's lines, closed with the file. Its decoder goes
// back to the pool at Close, which a read after can't reach.
type zstdFile struct {
	d *zstd.Decoder
	f *os.File
}

func (z *zstdFile) Read(p []byte) (int, error) {
	if z.d == nil {
		return 0, os.ErrClosed
	}
	return z.d.Read(p)
}

func (z *zstdFile) Close() error {
	if z.d == nil {
		return os.ErrClosed
	}
	z.d.Reset(nil)
	if _, kept, _ := streamShelf.Give(z.d, nil); !kept {
		streams.Put(z.d)
	}
	z.d = nil
	return z.f.Close()
}

// Title is a prompt made one short line: each run of ASCII white space (as
// regexp's \s) one space, trimmed, and cut at 160 characters. It reads only
// as far as it keeps, and one past: a pasted file as a prompt went through
// a regexp and into runes whole, 0.45 GB of a cold start's first 2 minutes.
func Title(s string) string {
	t, _ := TitleCut(s)
	return t
}

// TitleCut is title(s), and whether words were left past what it kept.
func TitleCut(s string) (string, bool) {
	const most = 160
	s = strings.TrimLeftFunc(s, unicode.IsSpace)
	b := make([]byte, 0, min(len(s), 4*most))
	n, in, i := 0, false, 0 // runes kept; in a run of \s
	for ; i < len(s) && n < most; i++ {
		switch c := s[i]; c {
		case '\t', '\n', '\f', '\r', ' ':
			if !in {
				b, n, in = append(b, ' '), n+1, true
			}
		default:
			_, w := utf8.DecodeRuneInString(s[i:])
			b, n, in = append(b, s[i:i+w]...), n+1, false
			i += w - 1
		}
	}
	if strings.IndexFunc(s[i:], func(r rune) bool { return !unicode.IsSpace(r) }) < 0 {
		return strings.TrimRightFunc(string(b), unicode.IsSpace), false
	}
	// as []rune made it: each byte not UTF-8 one U+FFFD
	return strings.TrimSpace(string([]rune(string(b)))) + "…", true
}

// CCCacheCreation is Claude Code's cache writes split by how long they are
// kept.
type CCCacheCreation struct {
	Ephemeral5m int `json:"ephemeral_5m_input_tokens"`
	Ephemeral1h int `json:"ephemeral_1h_input_tokens"`
}

// MoreOf is m to embed in a state: nil when it holds nothing.
func MoreOf(m StateMore) *StateMore {
	if m.Zero() {
		return nil
	}
	return &m
}

// RoutedSkill is the skill a read of path calls up through magpie's
// skill router (library's skill_router.go): an agent given magpie-skills
// (or the name the user gave it) reads a skill's SKILL.md under
// magpie-skills/.skills/<name>/ with its file tool, not its Skill tool.
// "" for any other path.
func RoutedSkill(path string) string {
	p := strings.ReplaceAll(path, `\`, "/")
	rest, ok := strings.CutSuffix(p, "/SKILL.md")
	if !ok {
		return ""
	}
	dir, name := pathpkg.Split(rest)
	entry, ok := strings.CutSuffix(dir, "/.skills/")
	if name == "" || !ok || !IsRouterSkill(pathpkg.Base(entry)) {
		return ""
	}
	return name
}

// RolloutTwin is a Codex rollout's file in its other form: the compressed
// one of a plain one, the plain one of a compressed one.
func RolloutTwin(p string) string {
	if q, ok := strings.CutSuffix(p, ZstSuffix); ok {
		return q
	}
	return p + ZstSuffix
}

// CachePath is where the parses are kept between runs.
func CachePath() string { return filepath.Join(filepath.Dir(catalog.CachePath()), "sessions.json") }

// MaxLine is the longest line looked at; a longer one (an image pasted
// inline) is stepped over.
const MaxLine = 32 << 20

// scanHead is scan with a look at each line's start first: head is given
// the line, or its first megabyte when it is longer, and a line it says no
// to is stepped over without being gathered (most of a Codex rollout's
// bytes are lines no one reads: compactions, tool output). A nil head
// wants every line.
// ScanHook, when a test sets it, is told where each scan of a file starts.
var ScanHook func(path string, off int64)

// ScanAt is scanHead telling fn where each line starts and ends in the file,
// and stopping when fn says so; what it returns is where the last line it
// handled ended.
// A compressed file's places are those of its lines decompressed; it is read
// from its start, what comes before off passed over.
func ScanAt(path string, off int64, head func([]byte) bool, fn func(b []byte, start, end int64) bool) (int64, error) {
	return ScanThin(path, off, head, nil, fn)
}

// ScanThin is ScanAt handing fn a long line thin says yes to, from its
// first chunk, with its strings cut to thinKeep bytes (thinner):
// what the line holds besides long strings is kept as it was, and the
// line is never gathered whole. A nil thin thins nothing.
func ScanThin(path string, off int64, head func([]byte) bool, thin func([]byte) (Thinner, bool), fn func(b []byte, start, end int64) bool) (int64, error) {
	if ScanHook != nil {
		ScanHook(path, off)
	}
	f, err := OpenLines(path)
	if err != nil {
		return off, err
	}
	defer f.Close()
	if s, ok := f.(io.Seeker); ok {
		if _, err := s.Seek(off, io.SeekStart); err != nil {
			return off, err
		}
	}
	r, release := LineReader(f, ScanBuffer(f, off))
	defer release()
	if _, ok := f.(io.Seeker); !ok && off > 0 {
		// passed over through the reader the lines are read with, not a
		// copy's buffer of its own
		if _, err := r.Discard(int(off)); err != nil {
			if errors.Is(err, io.EOF) {
				return off, nil
			}
			return off, err
		}
	}
	pf, plain := f.(*os.File)
	var long []byte
	var kept *[]byte // long's buffer, from longLines
	defer func() { giveLong(kept, long) }()
	var parts Blocks // a packed file's long line so far
	defer parts.Release()
	var n int64 // bytes of the line so far
	skip, seen := false, false
	var th Thinner // the line's state while it is thinned
	thinning := false
	for {
		chunk, err := r.ReadSlice('\n')
		first := n == 0
		n += int64(len(chunk))
		if errors.Is(err, bufio.ErrBufferFull) {
			if !seen && head != nil {
				seen = true
				skip = skip || !head(chunk)
			}
			if first && !skip && thin != nil {
				th, thinning = thin(chunk)
			}
			if thinning {
				if n > MaxLine {
					skip, thinning, long = true, false, long[:0]
				} else if !skip {
					long = th.Add(long, chunk)
				}
				continue
			}
			if plain && !skip && len(long) == 0 {
				// gathered in one buffer of the line's own size, not grown a
				// chunk at a time (~5 times the line allocated, #2515)
				if l := LineLen(pf, off, MaxLine+r.Size()); l > MaxLine+r.Size() {
					skip = true
				} else if l > cap(long) {
					kept, long = takeLong(l)
				}
			}
			switch {
			case skip || len(long)+parts.N+len(chunk) > MaxLine:
				skip, long = true, long[:0]
				parts.Release()
			case plain:
				long = append(long, chunk...)
			default:
				// a packed file's line has no length to read ahead: it is
				// kept in pooled blocks until its end, then gathered once
				// at its own size. Grown by append it allocated ~3.8 times
				// the line, most of what a cold read of packed rollouts
				// with pasted images allocated.
				parts.Add(chunk)
			}
			continue
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return off, nil
			}
			return off, err
		}
		if parts.N > 0 {
			if l := parts.N + len(chunk); l > cap(long) {
				kept, long = takeLong(l)
			}
			long = parts.AppendTo(long[:0])
			parts.Release()
		}
		b := chunk
		if thinning {
			long = th.Add(long, chunk)
			b = long
		} else if len(long) > 0 {
			long = append(long, chunk...)
			b = long
		}
		if !skip {
			if b = bytes.TrimSpace(b); len(b) > 0 && (seen || head == nil || head(b)) {
				if !fn(b, off, off+n) {
					return off + n, nil
				}
			}
		}
		off += n
		n, skip, seen, thinning, long = 0, false, false, false, long[:0]
	}
}

// longLines keep the buffers ScanAt gathers long lines in between scans:
// a line handed out from one is only good until the scan ends, as one
// from its read buffer is.
var longLines sync.Pool

// takeLong is an empty buffer of at least l bytes, from the pool when it
// has one that large (the one a scan had, too small, is let go).
func takeLong(l int) (*[]byte, []byte) {
	if p, ok := longShelf.Take(func(p *[]byte) bool { return cap(*p) >= l }); ok {
		return p, (*p)[:0]
	}
	if p, _ := longLines.Get().(*[]byte); p != nil {
		if cap(*p) >= l {
			return p, (*p)[:0]
		}
		longLines.Put(p)
	}
	b := make([]byte, 0, l)
	return &b, b
}

// giveLong gives the buffer long was gathered in back to the pool.
func giveLong(p *[]byte, long []byte) {
	if p == nil {
		return
	}
	*p = long[:cap(long)]
	if PoisonReleased {
		for i := range *p {
			(*p)[i] = 0xFF
		}
	}
	*p = (*p)[:0]
	if cap(*p) <= longShelved {
		// kept in place of a smaller one when the shelf is full
		out, kept, swapped := longShelf.Give(p, func(h, p *[]byte) bool { return cap(*h) < cap(*p) })
		if !kept {
			longLines.Put(p)
		} else if swapped {
			longLines.Put(out)
		}
		return
	}
	longLines.Put(p)
}

// longShelf keeps long-line buffers up to longShelved bytes across garbage
// collections; a longer one, rare, is left to longLines.
var longShelf Shelf[*[]byte]

const longShelved = 4 << 20

// Blocks hold a long line read from a packed file until its end is found:
// copied into 1 MiB blocks kept between scans, so the line is allocated
// only once, at its own length.
type Blocks struct {
	b []*[]byte
	N int // bytes held
}

var gatherBlocks = sync.Pool{New: func() any { b := make([]byte, 0, 1<<20); return &b }}

func (g *Blocks) Add(p []byte) {
	g.N += len(p)
	for len(p) > 0 {
		if len(g.b) == 0 || len(*g.b[len(g.b)-1]) == cap(*g.b[len(g.b)-1]) {
			g.b = append(g.b, gatherBlocks.Get().(*[]byte))
		}
		last := g.b[len(g.b)-1]
		k := min(len(p), cap(*last)-len(*last))
		*last = append(*last, p[:k]...)
		p = p[k:]
	}
}

func (g *Blocks) AppendTo(dst []byte) []byte {
	for _, b := range g.b {
		dst = append(dst, *b...)
	}
	return dst
}

func (g *Blocks) Release() {
	for _, b := range g.b {
		*b = (*b)[:0]
		gatherBlocks.Put(b)
	}
	g.b, g.N = g.b[:0], 0
}

// LineLen is the length, its newline included, of the line at off in f,
// read ahead without moving f: 0 when it has no end yet, and past most
// (but no further) for a longer one.
func LineLen(f *os.File, off int64, most int) int {
	buf := make([]byte, 64<<10)
	n := 0
	for n <= most {
		k, err := f.ReadAt(buf, off+int64(n))
		if i := bytes.IndexByte(buf[:k], '\n'); i >= 0 {
			return n + i + 1
		}
		n += k
		if err != nil {
			return 0
		}
	}
	return n
}

// ScanBuffer is the read buffer a reader of f needs for what is left of it
// from off: 1 MiB at most, and no more than that rest of a plain file.
// Every line reader of a session file sizes its buffer by it. Every scan
// took 1 MiB, and a start's read of ~4,600 mostly small session files
// (each read again from where it was left) allocated ~9 GB of them, which
// the GC's heap target followed up (#2776). A line longer than the buffer
// (a file grown since) is still read whole, through ScanAt's long line.
func ScanBuffer(f io.Reader, off int64) int {
	const most, least = 1 << 20, 16 << 10
	if pf, ok := f.(*os.File); ok {
		if info, err := pf.Stat(); err == nil {
			return int(min(most, max(least, info.Size()-off+1)))
		}
	}
	return most
}

// lineReaders keep ScanAt's read buffers between scans, one pool per
// power-of-two size from ScanBuffer's 16 KiB to its 1 MiB. Every scan
// allocated its own: a live magpie's start read ~3,200 Claude Code subagent
// files for their first lines (ccTask), most over 1 MiB, and with the
// session and call reads ScanAt allocated 6.3 GB in 48 minutes, 3.8 GB of
// it these buffers, while ~157 MB was live. A pool keeps about one buffer
// per reader running at once, and lets idle ones go at the next GCs.
var lineReaders [7]sync.Pool

// lineShelves keep a few of each first, across garbage collections.
var lineShelves [7]Shelf[*bufio.Reader]

// PoisonReleased, set by the tests, fills a buffer given back with 0xFF, so
// a reader that kept a line past its scan reads garbage and fails.
var PoisonReleased = false

// LineReader is a reader of f with a buffer of at least size bytes (at
// most 1 MiB); release gives the buffer back. A line handed out from it is
// only good until release: one kept longer is copied.
func LineReader(f io.Reader, size int) (*bufio.Reader, func()) {
	class := 0
	for class < len(lineReaders)-1 && 16<<10<<class < size {
		class++
	}
	r, _ := lineShelves[class].Take(nil)
	if r == nil {
		r, _ = lineReaders[class].Get().(*bufio.Reader)
	}
	if r == nil {
		r = bufio.NewReaderSize(nil, 16<<10<<class)
	}
	r.Reset(f)
	return r, func() {
		if PoisonReleased {
			r.Reset(poison{})
			r.Peek(r.Size())
		}
		r.Reset(nil)
		if _, kept, _ := lineShelves[class].Give(r, nil); !kept {
			lineReaders[class].Put(r)
		}
	}
}

type poison struct{}

func (poison) Read(b []byte) (int, error) {
	for i := range b {
		b[i] = 0xFF
	}
	return len(b), nil
}

// LastIndex is bytes.LastIndex(b, key), found going forward. LastIndex
// goes back a byte at a time (Rabin-Karp), and over Claude Code's lines,
// one holding a tool's whole output, it was ~8 s of a first start's CPU
// on a 14 GB history (#2278); Index skips ahead with the CPU's vector
// instructions. The line's tail is looked at first, where Claude Code
// writes the timestamp.
func LastIndex(b, key []byte) int {
	const tail = 1 << 10
	if len(key) == 0 {
		return len(b)
	}
	if len(b) > tail {
		if i := forwardLast(b[len(b)-tail:], key); i >= 0 {
			return len(b) - tail + i
		}
	}
	return forwardLast(b, key)
}

// forwardLast is the last key in b, found by Index from each one before;
// even a 1 KB tail took LastIndex ~1 µs.
func forwardLast(b, key []byte) int {
	last := -1
	for off := 0; off < len(b); {
		i := bytes.Index(b[off:], key)
		if i < 0 {
			break
		}
		last = off + i
		off = last + 1
	}
	return last
}

// TSAt reads the time of a line from its first (or last) "timestamp" key,
// without decoding the rest of it.
func TSAt(b []byte, last bool) time.Time {
	key := []byte(`"timestamp":"`)
	// the first is looked for only when it is the one asked: found before
	// each last one too, it was ~2 s of a first start's CPU (#2278)
	var i int
	if last {
		i = LastIndex(b, key)
	} else {
		i = bytes.Index(b, key)
	}
	if i < 0 {
		return time.Time{}
	}
	rest := b[i+len(key):]
	j := bytes.IndexByte(rest, '"')
	if j < 0 || j > 40 {
		return time.Time{}
	}
	t, _ := time.Parse(time.RFC3339Nano, string(rest[:j]))
	return t
}

var tag = lazyre.New(`</?[A-Za-z][\w-]*[^<>]*>`)

// Untagged is a message the agent or a harness wrapped in tags, as words.
func Untagged(s string) string { return Title(tag.ReplaceAllString(s, " ")) }

var SafeID = lazyre.New(`^[0-9A-Za-z_-]+$`)
