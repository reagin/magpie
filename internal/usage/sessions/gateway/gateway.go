package gateway

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yetone/magpie/internal/privacy/redact"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

const TurnMax = 1 << 20

const ReadMax = 128

// SessionMax is the most one session's turns of a day take, and
// the largest such file read back, whatever the store may hold.
const SessionMax = settings.GatewayKeepMBDefault << 20

// Cutoff is the oldest a recorded turn may be at now, as the user
// set (settings.GatewayKeepDays); the zero time when they are kept for
// ever.
func Cutoff(s settings.Settings, now time.Time) time.Time {
	keep, ok := s.GatewayKeep()
	if !ok {
		return time.Time{}
	}
	return now.Add(-keep)
}

// DayGone says whether a day's folder (its UTC date) is all
// before cutoff.
func DayGone(day string, cutoff time.Time) bool {
	if cutoff.IsZero() {
		return false
	}
	date, err := time.Parse(time.DateOnly, day)
	return err == nil && !date.Add(24*time.Hour).After(cutoff)
}

// Days are the day folders of root that may hold turns after
// cutoff, newest first.
func Days(root string, cutoff time.Time) ([]string, error) {
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var days []string
	for _, e := range entries {
		if _, err := time.Parse(time.DateOnly, e.Name()); err == nil && e.IsDir() && !DayGone(e.Name(), cutoff) {
			days = append(days, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(days)))
	return days, nil
}

var Mu sync.Mutex

var Generation uint64 = 1

// Turn is one captured client-facing exchange. Input may include replayed
// history; Output is only this request's reply. It is not a native session.
type Turn struct {
	Agent   string       `json:"agent"`
	Session string       `json:"session"`
	Time    time.Time    `json:"time"`
	Model   string       `json:"model"`
	Status  int          `json:"status"`
	Input   []store.Part `json:"input"`
	Output  []store.Part `json:"output"`
	Cut     bool         `json:"cut,omitempty"`
}

func Dir() string { return filepath.Join(settings.Dir(), "gateway-conversations") }

func Identity(agent, id string) string {
	b, _ := json.Marshal([]string{agent, id})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// SaveTurn keeps a bounded, scrubbed exchange. Recording is checked again
// under the same lock as disable-and-clear, so in-flight requests cannot refill it.
func SaveTurn(turn Turn) error {
	return saveTurn(turn, RecordingGeneration())
}

// RecordingGeneration returns the current consent generation. A
// request captures it when recording starts and must present the same value
// when saving, so clearing and re-enabling recording cannot resurrect old data.
func RecordingGeneration() uint64 {
	Mu.Lock()
	defer Mu.Unlock()
	return Generation
}

func SaveTurnGeneration(turn Turn, generation uint64) error {
	return saveTurn(turn, generation)
}

func saveTurn(turn Turn, generation uint64) error {
	Mu.Lock()
	allowed := settings.Shared().GatewayConversations && generation == Generation
	Mu.Unlock()
	if !allowed || turn.Agent == "" || turn.Session == "" {
		return nil
	}
	if turn.Time.IsZero() {
		turn.Time = time.Now()
	}
	if cutoff := Cutoff(settings.Shared(), time.Now()); turn.Time.Before(cutoff) {
		return nil
	}
	bound := func(parts []store.Part) []store.Part {
		left := 64 << 10 // Each direction gets its own budget; history cannot crowd out the reply.
		out := []store.Part{}
		for _, p := range parts {
			if left <= 0 {
				turn.Cut = true
				break
			}
			p.Text = string(redact.ScrubJSON([]byte(p.Text)))
			p.Name = redact.Scrub(p.Name)
			if len(p.Text) > min(left, 64<<10) {
				n := min(left, 64<<10)
				for n > 0 && !utf8.ValidString(p.Text[:n]) {
					n--
				}
				p.Cut += utf8.RuneCountInString(p.Text[n:])
				p.Text = p.Text[:n]
				turn.Cut = true
			}
			left -= len(p.Text) + len(p.Name) + 128
			out = append(out, p)
		}
		return out
	}
	turn.Input = bound(turn.Input)
	turn.Output = bound(turn.Output)
	b, err := json.Marshal(turn)
	if err != nil {
		return err
	}
	if len(b) > TurnMax {
		return errors.New("gateway conversation exceeds storage limit")
	}
	Mu.Lock()
	defer Mu.Unlock()
	if generation != Generation || !settings.Shared().GatewayConversations {
		return nil
	}
	dir := filepath.Join(Dir(), turn.Time.UTC().Format(time.DateOnly), Identity(turn.Agent, turn.Session))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// Append one bounded line; the cost is independent of other sessions and
	// of this session's earlier turns. Cleanup runs outside the request path.
	// Not O_APPEND: on Windows that opens the file for appending only, and
	// the truncate below, which drops a cut-off last line, is refused
	// ("Access is denied"), so every later turn of the session failed.
	// The line is written at the end found instead; Mu keeps
	// another save from writing between.
	path := filepath.Join(dir, "turns.jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	end, err := CompleteSize(f, info.Size())
	if err != nil {
		return err
	}
	// and no more than the whole store may take, when that is less
	most := int64(SessionMax)
	if store, ok := settings.Shared().GatewayKeepBytes(); ok {
		most = min(most, store)
	}
	if end+int64(len(b))+1 > most {
		return errors.New("gateway session exceeds storage limit")
	}
	// A process interrupted mid-append must not poison all later turns.
	if end != info.Size() {
		if err := f.Truncate(end); err != nil {
			return err
		}
	}
	_, err = f.WriteAt(append(b, '\n'), end)
	return errors.Join(err, f.Close())
}

// Ignore at most one unfinished turn; earlier complete lines remain intact.
func CompleteSize(f *os.File, size int64) (int64, error) {
	if size == 0 {
		return 0, nil
	}
	var last [1]byte
	if _, err := f.ReadAt(last[:], size-1); err != nil {
		return 0, err
	}
	if last[0] == '\n' {
		return size, nil
	}
	n := min(size, int64(TurnMax+1))
	tail := make([]byte, int(n))
	if _, err := f.ReadAt(tail, size-n); err != nil {
		return 0, err
	}
	if i := bytes.LastIndexByte(tail, '\n'); i >= 0 {
		return size - n + int64(i) + 1, nil
	}
	if n == size {
		return 0, nil
	}
	return 0, errors.New("unreadable gateway conversation")
}

// SetRecording changes only this machine's consent. Clear disables first.
func SetRecording(on, clear bool) error {
	Mu.Lock()
	defer Mu.Unlock()
	if clear || !on {
		Generation++
	}
	if err := settings.SetGatewayConversations(on && !clear); err != nil {
		return err
	}
	if clear {
		// deleted sessions' text in magpie's trash is recorded text too
		return errors.Join(os.RemoveAll(Dir()), clearTrash(nil))
	}
	return nil
}

// HasConversations says whether any gateway conversation text is kept,
// so the Sessions page offers to delete it only when there is something to
// delete. A folder that can't be read counts as holding some: the reader can
// still ask to clear it.
func HasConversations() bool {
	if paths, _ := TrashFiles(); len(paths) > 0 {
		return true
	}
	errFound := errors.New("found")
	err := filepath.WalkDir(Dir(), func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			return errFound
		}
		return nil
	})
	return err != nil && !errors.Is(err, os.ErrNotExist)
}

// PruneConversations removes expired date buckets even while recording is
// off, and the oldest files while the store takes more than its limit, both
// as the user set them (settings.GatewayKeepDays, GatewayKeepMB): kept for
// ever, nothing expires, and with no limit nothing is removed for its size.
// Reads enforce the exact cutoff too, between periodic cleanup passes.
func PruneConversations(now time.Time) error {
	s := settings.Shared()
	cutoff := Cutoff(s, now)
	limit, limited := s.GatewayKeepBytes()
	Mu.Lock()
	root, generation := Dir(), Generation
	// a deleted session's text in magpie's trash expires as it would have
	trashErr := clearTrash(func(d string) bool { return DayGone(d, cutoff) })
	Mu.Unlock()
	if trashErr != nil {
		return trashErr
	}
	type saved struct {
		path    string
		info    os.FileInfo
		expired bool
	}
	var files []saved
	var total int64
	// Walking and sorting never hold the lock needed by a response's save.
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		expired := DayGone(strings.Split(rel, string(filepath.Separator))[0], cutoff)
		files = append(files, saved{path, info, expired})
		total += info.Size()
		return nil
	})
	if err != nil {
		return err
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].expired != files[j].expired {
			return files[i].expired
		}
		return files[i].info.ModTime().Before(files[j].info.ModTime())
	})
	for _, f := range files {
		if !f.expired && (!limited || total <= limit) {
			continue
		}
		Mu.Lock()
		if generation != Generation || root != Dir() {
			Mu.Unlock()
			return nil
		}
		current, err := os.Stat(f.path)
		if err == nil && os.SameFile(current, f.info) && current.Size() == f.info.Size() && current.ModTime().Equal(f.info.ModTime()) {
			err = os.Remove(f.path)
			if err == nil {
				total -= f.info.Size()
				_ = os.Remove(filepath.Dir(f.path))
				_ = os.Remove(filepath.Dir(filepath.Dir(f.path)))
			}
		}
		Mu.Unlock()
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// ClearConversations removes every recorded conversation and the deleted
// ones in magpie's trash, for the Usage page's Clear all, leaving the
// recording as it is: a turn begun before keeps the generation it began
// under, so it can't put back what was cleared.
func ClearConversations() error {
	Mu.Lock()
	defer Mu.Unlock()
	Generation++
	HiddenMu.Lock()
	hidden := os.Remove(HiddenPath())
	HiddenMu.Unlock()
	if errors.Is(hidden, os.ErrNotExist) {
		hidden = nil
	}
	return errors.Join(os.RemoveAll(Dir()), clearTrash(nil), hidden)
}
