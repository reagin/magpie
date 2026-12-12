package sessions

// Gateway conversations are a separate, opt-in local store, not native agent
// files or the usage ledger. IDs are hashed before they become path components.

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage/sessions/gateway"
	"github.com/yetone/magpie/internal/usage/sessions/store"
	"github.com/yetone/magpie/internal/usage/sessions/workbuddy"
)

// SetGatewayRecording changes only this machine's consent. Clear disables first.
func SetGatewayRecording(on, clear bool) error {
	gateway.Mu.Lock()
	defer gateway.Mu.Unlock()
	if clear || !on {
		gateway.Generation++
	}
	if err := settings.SetGatewayConversations(on && !clear); err != nil {
		return err
	}
	if clear {
		// deleted sessions' text in magpie's trash is recorded text too
		return errors.Join(os.RemoveAll(gateway.Dir()), clearGatewayTrash(nil))
	}
	return nil
}

// HasGatewayConversations says whether any gateway conversation text is kept,
// so the Sessions page offers to delete it only when there is something to
// delete. A folder that can't be read counts as holding some: the reader can
// still ask to clear it.
func HasGatewayConversations() bool {
	if paths, _ := gatewayTrashFiles(); len(paths) > 0 {
		return true
	}
	errFound := errors.New("found")
	err := filepath.WalkDir(gateway.Dir(), func(_ string, d os.DirEntry, err error) error {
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

// PruneGatewayConversations removes expired date buckets even while recording is
// off, and the oldest files while the store takes more than its limit, both
// as the user set them (settings.GatewayKeepDays, GatewayKeepMB): kept for
// ever, nothing expires, and with no limit nothing is removed for its size.
// Reads enforce the exact cutoff too, between periodic cleanup passes.
func PruneGatewayConversations(now time.Time) error {
	s := settings.Shared()
	cutoff := gateway.Cutoff(s, now)
	limit, limited := s.GatewayKeepBytes()
	gateway.Mu.Lock()
	root, generation := gateway.Dir(), gateway.Generation
	// a deleted session's text in magpie's trash expires as it would have
	trashErr := clearGatewayTrash(func(d string) bool { return gateway.DayGone(d, cutoff) })
	gateway.Mu.Unlock()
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
		expired := gateway.DayGone(strings.Split(rel, string(filepath.Separator))[0], cutoff)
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
		gateway.Mu.Lock()
		if generation != gateway.Generation || root != gateway.Dir() {
			gateway.Mu.Unlock()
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
		gateway.Mu.Unlock()
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// GatewayTranscript reads recent captured exchanges. Only a full matching
// previous history prefix is removed, never equal text found elsewhere in a chat.
func GatewayTranscript(agent, id string) (Transcript, error) {
	out := Transcript{Parts: []store.Part{}, Source: "gateway"}
	if agent == "" || id == "" {
		return out, errors.New("no such session")
	}
	now := time.Now()
	cutoff := gateway.Cutoff(settings.Shared(), now)
	gateway.Mu.Lock()
	defer gateway.Mu.Unlock()
	days, err := gateway.Days(gateway.Dir(), cutoff)
	if err != nil {
		return out, err
	}
	var paths []string
	for _, day := range days {
		dir := filepath.Join(gateway.Dir(), day, gateway.Identity(agent, id))
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return out, err
		}
		for _, e := range entries {
			if e.Type().IsRegular() && (strings.HasSuffix(e.Name(), ".json") || e.Name() == "turns.jsonl") {
				paths = append(paths, filepath.Join(dir, e.Name()))
			}
		}
	}
	var turns []gateway.Turn
	keep := func(turn gateway.Turn) {
		if turn.Agent != agent || turn.Session != id || turn.Time.Before(cutoff) {
			return
		}
		turns = append(turns, turn)
		if len(turns) > gateway.ReadMax*2 {
			sort.SliceStable(turns, func(i, j int) bool { return turns[i].Time.Before(turns[j].Time) })
			turns = slices.Clone(turns[len(turns)-gateway.ReadMax:])
			out.Cut = true
		}
	}
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			return out, err
		}
		if strings.HasSuffix(path, ".jsonl") {
			var info os.FileInfo
			info, err = f.Stat()
			if err != nil {
				f.Close()
				return out, err
			}
			if info.Size() > gateway.SessionMax {
				f.Close()
				return out, errors.New("gateway session exceeds storage limit")
			}
			var end int64
			end, err = gateway.CompleteSize(f, info.Size())
			if err != nil {
				f.Close()
				return out, err
			}
			out.Cut = out.Cut || end != info.Size()
			scan := bufio.NewScanner(io.LimitReader(f, end))
			scan.Buffer(make([]byte, 64<<10), gateway.TurnMax+1)
			for scan.Scan() {
				var turn gateway.Turn
				if json.Unmarshal(scan.Bytes(), &turn) != nil {
					f.Close()
					return out, errors.New("unreadable gateway conversation")
				}
				keep(turn)
			}
			err = scan.Err()
		} else {
			// Read the original per-turn files until their retention expires.
			var data []byte
			data, err = io.ReadAll(io.LimitReader(f, gateway.TurnMax+1))
			var turn gateway.Turn
			if err == nil && (len(data) > gateway.TurnMax || json.Unmarshal(data, &turn) != nil) {
				err = errors.New("unreadable gateway conversation")
			}
			if err == nil {
				keep(turn)
			}
		}
		f.Close()
		if err != nil {
			return out, err
		}
	}
	sort.SliceStable(turns, func(i, j int) bool { return turns[i].Time.Before(turns[j].Time) })
	if len(turns) > gateway.ReadMax {
		turns = turns[len(turns)-gateway.ReadMax:]
		out.Cut = true
	}
	var previous, system []store.Part
	for _, turn := range turns {
		out.Captured++
		out.Cut = out.Cut || turn.Cut
		// Context is kept independently because it is repeated before every
		// request's conversation, rather than being a new conversational turn.
		var context, input []store.Part
		for _, p := range turn.Input {
			if p.Role == "system" {
				context = append(context, p)
			} else {
				input = append(input, p)
			}
		}
		if !slices.Equal(context, system) {
			for _, p := range context {
				if !out.add(true, p) {
					return out, nil
				}
			}
			system = context
		}
		fresh := input
		if len(previous) > 0 && len(input) >= len(previous) && slices.Equal(input[:len(previous)], previous) {
			fresh = input[len(previous):]
		}
		for _, p := range fresh {
			// a turn WorkBuddy (or Cursor) sends as its context and the
			// user's words in one block, as in its own files (wbTyped)
			parts := []store.Part{p}
			if p.Role == "user" && p.Kind == "text" && strings.HasPrefix(strings.TrimSpace(p.Text), "<") {
				if split, ok := workbuddy.Split(p.Text); ok {
					parts = split
				}
			}
			for _, p := range parts {
				if !out.add(true, p) {
					return out, nil
				}
			}
		}
		for _, p := range turn.Output {
			if !out.add(false, p) {
				return out, nil
			}
		}
		previous = append(slices.Clone(input), turn.Output...)
	}
	return out, nil
}
