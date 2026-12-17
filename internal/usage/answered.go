package usage

import (
	"bufio"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/provider"
)

// Who answered each conversation is the gateway's own state, not a count:
// a Codex conversation's sealed reasoning opens only on the account that
// sealed it, and the gateway looks that account up for a lead affinity
// has let go (#1367). It was read from usage.jsonl, which kept the log
// from ever being cleared. answered.jsonl keeps it apart: each call Append
// writes that a provider answered notes who answered its conversation, for
// answersKeep, and ClearAll leaves it.
//
// The file is one line a conversation's answerer, written when it first
// answers and again when its latest answer is a day newer than the line;
// reading folds the lines, the newest winning, and writes the file again
// without the lines past answersKeep once those are most of it. Its first
// line says the log's last answersKeep was read in: a magpie that had no
// file reads them once (answeredSeed), so a lead answered before the file
// was kept is still found.

// answersKeep is how long a conversation's answerers are kept: the longest
// the gateway looks one up for (codex.SealerKeep).
const answersKeep = 30 * 24 * time.Hour

// answerRenote is how much newer an answer is than its line before the line
// is written again: the line's time only decides when it is let go.
const answerRenote = 24 * time.Hour

// Answer is a call that answered a conversation, as the gateway tells who
// sealed it: the provider and the account or key that answered, where the
// call went and to which endpoint, its kind, and when the latest such call
// was.
type Answer struct {
	Provider string    `json:"p"`
	Account  string    `json:"a,omitempty"`
	KeyID    string    `json:"k,omitempty"`
	Host     string    `json:"h,omitempty"`
	Endpoint string    `json:"e,omitempty"`
	Kind     string    `json:"kind,omitempty"`
	At       time.Time `json:"t"`
}

// same is whether a and b are the same answerer, whenever they answered.
func (a Answer) same(b Answer) bool {
	a.At, b.At = time.Time{}, time.Time{}
	return a == b
}

// answerLine is a line of the file: an answerer of conversation C, or the
// first line saying the log was read in.
type answerLine struct {
	C      string `json:"c,omitempty"`
	Seeded bool   `json:"seeded,omitempty"`
	Answer
}

// answerKeepEach is the most answerers a conversation keeps, the latest.
const answerKeepEach = 16

var answered struct {
	sync.Mutex
	path  string
	by    map[string][]Answer // by conversation
	lines int                 // in the file
	// seeded: the file says the log was read in, or there is no log
	seeded bool
}

func answeredPath() string { return filepath.Join(filepath.Dir(provider.Path()), "answered.jsonl") }

// answeredLoad reads the file once for its path, under answered's lock.
func answeredLoad() {
	p := answeredPath()
	if answered.by != nil && answered.path == p {
		return
	}
	answered.path, answered.by, answered.lines, answered.seeded = p, map[string][]Answer{}, 0, false
	f, err := os.Open(p)
	if err != nil {
		return
	}
	defer f.Close()
	cut := Clock().Add(-answersKeep)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 4096), 1<<20)
	for sc.Scan() {
		var l answerLine
		if json.Unmarshal(sc.Bytes(), &l) != nil {
			continue
		}
		answered.lines++
		if l.Seeded {
			answered.seeded = true
		}
		if l.C != "" && l.At.After(cut) {
			answerFold(l.C, l.Answer)
		}
	}
	live := 0
	for _, as := range answered.by {
		live += len(as)
	}
	if answered.lines > 2*live+1000 {
		answeredRewrite()
	}
}

// answerFold keeps a as an answerer of conv in memory: the same answerer's
// later time, or a new one, the latest answerKeepEach. It reports whether
// the file should be told: a new answerer, or one a day newer.
func answerFold(conv string, a Answer) bool {
	as := answered.by[conv]
	if i := slices.IndexFunc(as, a.same); i >= 0 {
		if !a.At.After(as[i].At) {
			return false
		}
		renote := a.At.Sub(as[i].At) >= answerRenote
		as[i].At = a.At
		return renote
	}
	as = append(as, a)
	if len(as) > answerKeepEach {
		slices.SortFunc(as, func(x, y Answer) int { return y.At.Compare(x.At) })
		as = as[:answerKeepEach]
	}
	answered.by[conv] = as
	return true
}

// answerWrite appends lines to the file. Errors are swallowed: keeping who
// answered must never break the call that did.
func answerWrite(lines ...answerLine) {
	if len(lines) == 0 {
		return
	}
	var b []byte
	for _, l := range lines {
		j, err := json.Marshal(l)
		if err != nil {
			continue
		}
		b = append(append(b, j...), '\n')
	}
	f, err := os.OpenFile(answered.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrNotExist) && os.MkdirAll(filepath.Dir(answered.path), 0o755) == nil {
		f, err = os.OpenFile(answered.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	}
	if err != nil {
		return
	}
	defer f.Close()
	if _, err := f.Write(b); err == nil {
		answered.lines += len(lines)
	}
}

// answeredRewrite writes the file again with what is kept, through a temp
// file and a rename.
func answeredRewrite() {
	lines := []answerLine{}
	if answered.seeded {
		lines = append(lines, answerLine{Seeded: true})
	}
	for conv, as := range answered.by {
		for _, a := range as {
			lines = append(lines, answerLine{C: conv, Answer: a})
		}
	}
	var b []byte
	for _, l := range lines {
		j, err := json.Marshal(l)
		if err == nil {
			b = append(append(b, j...), '\n')
		}
	}
	dir := filepath.Dir(answered.path)
	if os.MkdirAll(dir, 0o755) != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, "answered.jsonl.*")
	if err != nil {
		return
	}
	_, err = tmp.Write(b)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), answered.path)
	}
	if err != nil {
		os.Remove(tmp.Name())
		return
	}
	answered.lines = len(lines)
}

// answerOf is the answer r is, and the conversations it answered; none for
// a call that answered no conversation the gateway routed: one without a
// session, refused or failed, reported by an app, made on another computer,
// or with no provider.
func answerOf(r Record) (Answer, []string) {
	if r.Provider == "" || r.Provider == "magpie" || r.IsRejected() || r.IsReported() || r.Status <= 0 || r.Status >= 400 || r.Computer != "" {
		return Answer{}, nil
	}
	var convs []string
	for _, c := range []string{r.Session, r.NativeSession} {
		if c != "" && !slices.Contains(convs, c) {
			convs = append(convs, c)
		}
	}
	return Answer{Provider: r.Provider, Account: r.ProviderAccount, KeyID: r.ProviderKeyID, Host: r.Host, Endpoint: r.Endpoint, Kind: r.Kind, At: r.Time}, convs
}

// answeredNew notes the conversations r answered, as Append writes it.
func answeredNew(r Record) {
	a, convs := answerOf(r)
	if len(convs) == 0 {
		return
	}
	answered.Lock()
	defer answered.Unlock()
	answeredLoad()
	var lines []answerLine
	for _, c := range convs {
		if answerFold(c, a) {
			lines = append(lines, answerLine{C: c, Answer: a})
		}
	}
	answerWrite(lines...)
}

// answeredSeed reads the log's last answersKeep in, once for a file that
// never had it, and says so in the file: a magpie whose file was missing
// had its answers in the log alone.
func answeredSeed() {
	answered.Lock()
	answeredLoad()
	seeded := answered.seeded
	answered.Unlock()
	if seeded {
		return
	}
	// read outside the lock: Append notes into it meanwhile
	type seen struct {
		conv string
		a    Answer
	}
	var all []seen
	Visit(Clock().Add(-answersKeep), func(r Record) {
		a, convs := answerOf(r)
		for _, c := range convs {
			all = append(all, seen{c, a})
		}
	})
	answered.Lock()
	defer answered.Unlock()
	answeredLoad()
	if answered.seeded {
		return
	}
	for _, s := range all {
		answerFold(s.conv, s.a)
	}
	answered.seeded = true
	answeredRewrite()
}

// AnsweredIn is who answered any of convs since then, each once at its
// latest, the latest first.
func AnsweredIn(since time.Time, convs []string) []Answer {
	answeredSeed()
	answered.Lock()
	defer answered.Unlock()
	answeredLoad()
	var out []Answer
	for _, c := range convs {
		for _, a := range answered.by[c] {
			if a.At.Before(since) {
				continue
			}
			if i := slices.IndexFunc(out, a.same); i < 0 {
				out = append(out, a)
			} else if a.At.After(out[i].At) {
				out[i].At = a.At
			}
		}
	}
	slices.SortStableFunc(out, func(a, b Answer) int { return b.At.Compare(a.At) })
	return out
}
