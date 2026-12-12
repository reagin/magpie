package sessions

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/agy"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// Antigravity CLI's (agy's) calls (#2097, parkavenue9639: a call agy made
// without magpie was counted nowhere). Each conversation keeps a transcript
// of its steps in
// ~/.gemini/antigravity-cli/brain/<conversation id>/.system_generated/logs/transcript_full.jsonl,
// one JSON object a line. A model's step, as agy 1.2.16 writes it (tried in
// a sandbox against a fake Gemini endpoint):
//
//	{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE",
//	 "created_at":"2026-10-14T06:12:41Z","input_tokens":702,"cache_read_tokens":300,
//	 "output_tokens":9,"content":"…"}
//
// Those are the step's own counts: input_tokens is the prompt less what was
// read from the cache, and output_tokens holds the thoughts as well as the
// answer, as the gateway counts a Gemini reply. created_at is when the step
// began, to the second. A transcript an older agy wrote has the same lines
// without the token fields; they are left out, not counted as zero.
//
// The step names no model, nor the account. The model is in the
// conversation's database, conversations/<conversation id>.db beside
// brain/, the layout the Antigravity app keeps (antigravity_app.go: agy's
// language server is the app's): a step's metadata field 20.3 is its
// generator's gen_metadata idx, and the generator's field 1.19 the served
// model's id ("gemini-4-argon"; agy 1.5.6's real rows on #3147 and #4805).
// A generator also names the step it answered in its field 1.20, a list of
// {1 key, 2 value}: "last_step_index" n is step n+1, which stands when the
// step's own row can't be read. A call whose model can't be read keeps
// none (DvnT662 on X: Usage → Requests showed agy's own calls with no
// model). The provider stays unknown. A step agy sent through magpie is
// the gateway's to count: usage's matcher pairs it with the gateway's
// record by its tokens and time (agy sends no session header).
//
// How long a step's call took, and how long to its first token, are its
// steps row's too (agy.StepTimesOf; guyng35955 on X: Usage → Requests had no
// first-token time, duration or speed for agy's own calls). The
// transcript's created_at is to the second only.

// agySessionDirs are the folders whose conversations the Sessions page
// lists: agy's own (AgyDir) and each isolated account Cindy gives agy
// (cindyAgyDirs). The latter are read only, as their account state belongs
// to Cindy, and only while Cindy's sessions are read too: what is in them
// is Cindy's (cindyRan).
func agySessionDirs() []string {
	if !store.Reads("cindy") {
		return []string{agy.Dir()}
	}
	return append([]string{agy.Dir()}, cindyAgyDirs()...)
}

// agyDataDirs are the folders agy keeps conversations in on this computer:
// those the Sessions page lists (agySessionDirs) and its ACP call sources
func agyDataDirs() []string { return append(agySessionDirs(), agy.CallOnlyDirs()...) }

// agyCallFiles are each conversation's transcript_full.jsonl, in every
// folder agy keeps them in (agyDataDirs). A file's size and time take in
// its conversation's database and write-ahead log, so a model agy writes
// there after the step is read still reads the calls again.
func agyCallFiles() []store.File {
	if !store.Reads("agy") {
		return nil
	}
	var out []store.File
	for i, d := range agySessionDirs() {
		fs := agyTranscripts(d)
		if i > 0 {
			prefix := cindyAgyPrefix(d)
			for j := range fs {
				fs[j].Key = "agy:" + prefix + strings.TrimPrefix(fs[j].Key, "agy:")
			}
		}
		out = append(out, fs...)
	}
	for _, d := range agy.CallOnlyDirs() {
		out = append(out, agyTranscripts(d)...)
	}
	for i := range out {
		agy.CallStat(&out[i])
	}
	return out
}

// agyStepModels is the model of each step of a conversation's database,
// by the step's index; nil when the database can't be read.
func agyStepModels(path string) map[int]string {
	models, _ := agyStepsOf(path)
	return models
}

// agyStepsOf is the model of each step of a conversation's database, and
// how long each step's model call took (agy.StepTimesOf), by the step's index;
// nil when the database can't be read.
func agyStepsOf(path string) (map[int]string, map[int]agy.StepTimes) {
	if _, err := os.Stat(path); err != nil {
		return nil, nil
	}
	db, done, err := openAppStore(path)
	if err != nil {
		return nil, nil
	}
	defer done()
	tx, err := db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, nil
	}
	defer tx.Rollback()
	out := map[int]string{}
	times := map[int]agy.StepTimes{}
	gens := map[int64]string{}
	rows, err := tx.Query("SELECT idx, data FROM gen_metadata WHERE data IS NOT NULL")
	if err != nil {
		return nil, nil
	}
	for rows.Next() {
		var idx int64
		var b []byte
		if rows.Scan(&idx, &b) != nil {
			continue
		}
		m := agy.AppModel(b)
		if m == "" {
			continue
		}
		gens[idx] = m
		if step, ok := agy.GenStep(b); ok {
			out[step] = m
		}
	}
	rows.Close()
	rows, err = tx.Query("SELECT idx, metadata FROM steps WHERE metadata IS NOT NULL")
	if err != nil {
		return out, times
	}
	defer rows.Close()
	for rows.Next() {
		var idx int64
		var b []byte
		if rows.Scan(&idx, &b) != nil {
			continue
		}
		// a step's place names its generator, generator 0 by leaving it
		// out (as antigravityRead reads it)
		var gen int64
		if agy.PbWalk(b, func(num int, v uint64, d []byte) {
			if num == 20 && d != nil {
				_ = agy.PbWalk(d, func(n int, v uint64, d []byte) {
					if n == 3 && d == nil {
						gen = int64(v)
					}
				})
			}
		}) != nil {
			continue
		}
		if m, ok := gens[gen]; ok {
			out[int(idx)] = m
		}
		if t := agy.StepTimesOf(b); t.Millis > 0 {
			times[int(idx)] = t
		}
	}
	return out, times
}

// readAgyCalls reads a transcript whole: agy may write a step's line again
// as it finishes, and a step is counted once by its index.
func readAgyCalls(f store.File) (*store.CallFile, bool) {
	r, err := os.Open(f.Path)
	if err != nil {
		return &store.CallFile{Path: f.Path, Agent: "agy"}, false
	}
	defer r.Close()
	st := &store.CallFile{Agent: "agy", Path: f.Path, Session: strings.TrimPrefix(f.Key, "agy:")}
	at := map[int]int{} // a step's index → its call in st.Calls
	br := bufio.NewReaderSize(r, store.ScanBuffer(r, 0))
	for {
		b, err := br.ReadBytes('\n')
		if err != nil && (!errors.Is(err, io.EOF) || len(bytes.TrimSpace(b)) == 0) {
			break
		}
		b = bytes.TrimSpace(b)
		if len(b) > 0 && len(b) <= store.MaxLine && bytes.Contains(b, agy.Tokens) {
			var s agy.Step
			if json.Unmarshal(b, &s) == nil {
				if c, ok := agyCall(st, s); ok {
					if i, seen := at[*s.Step]; seen {
						st.Calls[i] = c
					} else {
						at[*s.Step] = len(st.Calls)
						st.Calls = append(st.Calls, c)
					}
				}
			}
		}
		if err != nil {
			break
		}
	}
	if len(at) > 0 {
		models, times := agyStepsOf(agy.ConversationDB(f.Path))
		for step, i := range at {
			if models != nil {
				st.Calls[i].Model = models[step]
			}
			t := times[step]
			st.Calls[i].TTFT, st.Calls[i].Millis = t.Ttft, t.Millis
		}
	}
	return st, true
}

// agyCall is a model's step as a call.
func agyCall(st *store.CallFile, s agy.Step) (store.Call, bool) {
	if s.Source != "MODEL" || s.Step == nil || s.Input == nil || s.Output == nil {
		return store.Call{}, false
	}
	t, err := time.Parse(time.RFC3339, s.CreatedAt)
	if err != nil {
		return store.Call{}, false
	}
	c := store.Call{Agent: "agy", Time: t, Session: st.Session, File: st.Path, Tokens: store.Tokens{Input: *s.Input, Output: *s.Output}}
	if s.CacheRead != nil {
		c.CacheRead = *s.CacheRead
	}
	if c.Tokens.Zero() {
		return store.Call{}, false
	}
	c.Msg = st.Str("agy:" + st.Session + ":" + strconv.Itoa(*s.Step))
	return c, true
}
