package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/yetone/magpie/internal/platform/filelock"
	"github.com/yetone/magpie/internal/platform/steady"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage/sessions/codex"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// A Codex conversation magpie compacted keeps magpie's compaction item in
// its rollout, and Codex sends it back with every later turn: to OpenAI
// itself, once magpie is quit or disconnected, it is refused
// (invalid_encrypted_content) and the conversation can't go on (LukeMa on
// X). PortCodexRollouts writes, in each rollout that has one, the message
// it stands for in its place (codexsummary.Message): what Codex's own
// local compaction keeps, and what the gateway sends for it anyway, so a
// rollout so written reads the same through magpie and goes on without it.
//
// A reasoning item magpie gave Codex with Claude's block in its
// encrypted_content (claudeseal) is refused the same way; it is written
// as its summary, as the gateway sends it to OpenAI.
//
// A reasoning item magpie gave Codex for a reply another vendor made
// (WorkBuddy, DeepSeek, Kimi …) isn't one OpenAI sealed, and once Codex
// talks to OpenAI itself every turn of the thread is refused, which
// Codex doesn't retry (hentulong on X, after routing Codex to WorkBuddy
// and back; each tried on a real ChatGPT account):
//   - a summary and no encrypted_content: the history is taken as a
//     warmup, and the turn sent on it with previous_response_id is
//     refused, 400 unsupported_persisted_item_context, "Persisted response
//     contains hosted-tool, compaction, or unverifiable hidden reasoning
//     state that Rustponses cannot replay";
//   - its reasoning_text in content: 400 array_above_max_length
//     ("Invalid 'input[5].content': array too long");
//   - another API's encrypted_content: invalid_encrypted_content.
//
// Every reasoning item OpenAI didn't seal (its encrypted_content is a
// Fernet token, "gAAAA…"), one with Claude's block too, is written as
// magpie_reasoning, a type Codex reads as one it doesn't know
// (ResponseItem::Other), its summary and content kept for magpie's own
// reading. Codex never sends one that is a response_item; one in a
// compacted line's replacement_history it sends as "other", which OpenAI
// refuses (codex-cli 0.165.0), so there it is left out. That is done only as magpie lets Codex go
// (PortCodexRolloutsLeft), as through magpie the gateway sends each as
// the model it goes to takes it (a DeepSeek or Kimi one gets its
// reasoning back from them), and only in a thread begun on OpenAI's or
// magpie's provider: one on another provider of the user's own is theirs.
//
// Only magpie's compaction items and those reasoning items change, in
// whichever line holds them (a response_item, a compacted line's
// replacement_history); every other line keeps its bytes, and the file
// its line count, mode and time. A rollout is changed as Codex publishes
// a compressed one
// (codex-rs/rollout/src/writer_lock.rs, try_acquire_for_publication):
// under its home's coordination lock, and only when no Codex holds the
// thread's writer lock, so never under a Codex that has the thread open.
// One that does is left for a later pass. A Codex home without
// thread-writer-locks (a Codex from before them) is left alone, as there
// is no telling whether a Codex is writing there.

// PortCodexRollouts makes the rollouts of the Codex home home portable,
// those written since the last whole pass and those it left before, until
// ctx ends. The first pass reads every rollout written since magpie began
// to compact; later ones only what changed since.
func PortCodexRollouts(ctx context.Context, home string) (codex.Port, error) {
	return portCodexRollouts(ctx, home, false)
}

// PortCodexRolloutsLeft is PortCodexRollouts for a Codex that no longer
// goes through magpie: magpie's reasoning items are written as
// magpie_reasoning too, as OpenAI can't take them as a base.
func PortCodexRolloutsLeft(ctx context.Context, home string) (codex.Port, error) {
	return portCodexRollouts(ctx, home, true)
}

func portCodexRollouts(ctx context.Context, home string, left bool) (codex.Port, error) {
	var res codex.Port
	locks := filepath.Join(home, "thread-writer-locks")
	if fi, err := os.Stat(locks); err != nil || !fi.IsDir() {
		return res, nil
	}
	// one pass at a time across magpies
	unlock, held := filelock.Lock(codex.PortPath()+".lock", 0)
	if !held {
		return res, nil
	}
	defer unlock()
	var st codex.PortState
	if b, err := os.ReadFile(codex.PortPath()); err == nil {
		if json.Unmarshal(b, &st) != nil {
			st = codex.PortState{} // unreadable: a whole pass again, which only costs time
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return res, err
	}
	if st.Homes == nil {
		st.Homes = map[string]codex.PortHome{}
	}
	key, first := filepath.Clean(home), codex.PortFirst
	if left {
		key, first = key+codex.LeftKey, codex.LeftFirst
	}
	was := st.Homes[key]
	since := first
	if !was.Since.IsZero() && was.Refit {
		since = was.Since.Add(-codex.PortSlack)
	}
	start := time.Now()
	var due []string
	seen := map[string]bool{}
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			due = append(due, p)
		}
	}
	for _, p := range was.Pending {
		for _, q := range []string{p, store.RolloutTwin(p)} { // Codex may have compressed it since
			if fi, err := os.Stat(q); err == nil && fi.Mode().IsRegular() {
				add(q)
			}
		}
	}
	for _, folder := range []string{"sessions", "archived_sessions"} {
		root := filepath.Join(home, folder)
		if codex.RolloutsChangedSince(root, since, add) {
			continue
		}
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || codex.ThreadOf(d.Name()) == "" {
				return nil
			}
			if fi, err := d.Info(); err == nil && fi.Mode().IsRegular() && !fi.ModTime().Before(since) {
				add(p)
			}
			return nil
		})
	}
	res.Done = true
	var pending []string
	for i, p := range due {
		if ctx.Err() != nil {
			res.Done = false
			pending = append(pending, due[i:]...)
			break
		}
		changed, err := codex.PortRollout(ctx, home, p, left)
		switch {
		case errors.Is(err, codex.ErrRolloutHeld):
			res.Held = append(res.Held, p)
			pending = append(pending, p)
		case err != nil:
			if ctx.Err() != nil {
				res.Done = false
				pending = append(pending, due[i:]...)
				break
			}
			log.Printf("codex rollout %s: %v", p, err)
		case changed:
			res.Rewritten = append(res.Rewritten, p)
		}
		if !res.Done {
			break
		}
	}
	now := codex.PortHome{Since: was.Since, Pending: pending, Lineage: was.Lineage, Refit: was.Refit}
	if res.Done && !was.Lineage {
		fixed, whole := codex.RepairLineages(ctx, home)
		res.Repaired = fixed
		now.Lineage = whole
	}
	if res.Done {
		now.Since, now.Refit = start, true
	} else {
		now.Pending = append(now.Pending, was.Pending...)
		now.Pending = codex.Uniq(now.Pending)
	}
	st.Homes[key] = now
	b, _ := json.MarshalIndent(st, "", "  ")
	if err := os.MkdirAll(settings.Dir(), 0o700); err != nil {
		return res, err
	}
	return res, steady.WriteFile(codex.PortPath(), b, 0o600)
}

// Codex keeps places in a rollout by byte: a fork's or a revert's
// rollout names where its parent's history ends (session_meta's
// history_base.end_byte_offset), and Codex's state database where each
// turn starts and ends and how far it has read (thread_turns,
// thread_history_projection_state). A rewritten line that is shorter or
// longer moves every place after it, and a rollout that shrinks leaves
// them past its end: Codex then won't open the thread ("invalid paginated
// history lineage …: cutoff byte offset is past the source rollout",
// xybio on Discord). So a line magpie rewrites keeps its length: a
// shorter one is padded with spaces after its JSON, which Codex's reader
// (serde_json) skips, and a longer one, in a rollout whose history is
// paginated, is not written at all.
