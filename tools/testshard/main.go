// testshard runs the tests of Go packages in several processes at once.
//
// go test runs a package's tests one after another in one process, and
// gateway's cannot run in parallel inside it: they set HOME and swap
// package-level state. testshard builds each package's test binary,
// splits its top-level tests into batches by how long each took last time,
// and runs the batches from one queue in -n processes, longest first. A
// package's tests then take about as long as its slowest batch rather than
// their sum. Binaries build while others' tests run, the packages whose
// tests took longest first.
//
//	go run ./tools/testshard [-n 10] [-run regexp] [-tags list] [packages]
//
// Packages default to ./... . -run picks top-level tests by name. The
// durations are kept in the user's cache folder (magpie/testshard.json)
// and only order the work: with none recorded every test counts the same.
package main

import (
	"bufio"
	"bytes"
	"container/heap"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/platform/proc"
)

// unknownTook is what a test no run has timed yet counts for.
const unknownTook = 0.2

// batchesPerWorker is how many batches each process gets, so a worker that
// finishes early takes another and none is left with a long tail alone.
const batchesPerWorker = 4

// leastBatch is the shortest batch worth a process: each one starts the
// test binary again, and its TestMain may take a second. firstBatch is the
// size when no run has timed anything yet.
const leastBatch, firstBatch = 2.0, 30.0

type pkg struct {
	path, dir string
	cost      float64 // its tests' recorded durations, summed

	mu       sync.Mutex
	buildErr string
	tests    []string
	left     int // batches not yet run
	results  []result
	failed   []failure
}

type result struct {
	test string
	took float64
}

type failure struct {
	test, output string
	process      bool // the process ended, not one test
}

type batch struct {
	p     *pkg
	bin   string
	tests []string
	took  float64
}

func main() {
	workers := flag.Int("n", runtime.NumCPU(), "processes run at once")
	run := flag.String("run", "", "run only the top-level tests whose names match this regexp")
	tags := flag.String("tags", "", "build tags, as go test -tags")
	timeout := flag.Duration("timeout", 10*time.Minute, "how long one batch may run")
	flag.Parse()
	patterns := flag.Args()
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}
	var only *regexp.Regexp
	if *run != "" {
		var err error
		if only, err = regexp.Compile(*run); err != nil {
			fatal(err)
		}
	}
	start := time.Now()
	pkgs, err := listPackages(patterns, *tags)
	if err != nil {
		fatal(err)
	}
	bins, err := os.MkdirTemp("", "testshard-")
	if err != nil {
		fatal(err)
	}
	defer os.RemoveAll(bins)
	took := loadTimes()
	total := 0.0
	for _, p := range pkgs {
		for k, d := range took {
			if strings.HasPrefix(k, p.path+" ") {
				p.cost += d
			}
		}
		total += p.cost
	}
	size := firstBatch
	if total > 0 {
		size = max(total/float64(*workers*batchesPerWorker), leastBatch)
	}
	sort.SliceStable(pkgs, func(i, j int) bool { return pkgs[i].cost > pkgs[j].cost })

	q := newQueue()
	done := make(chan *pkg)
	var building sync.WaitGroup
	toBuild := make(chan int)
	for range max(runtime.NumCPU()/2, 1) {
		building.Add(1)
		go func() {
			defer building.Done()
			for i := range toBuild {
				p := pkgs[i]
				bin := filepath.Join(bins, fmt.Sprintf("%d.test", i))
				bs, err := prepare(p, bin, *tags, only, took, size)
				switch {
				case err != nil:
					p.buildErr = err.Error()
					done <- p
				case len(bs) == 0:
					done <- p
				default:
					q.push(bs...)
				}
			}
		}()
	}
	go func() {
		for i := range pkgs {
			toBuild <- i
		}
		close(toBuild)
		building.Wait()
		q.close()
	}()
	var running sync.WaitGroup
	for range *workers {
		running.Add(1)
		go func() {
			defer running.Done()
			for {
				b, ok := q.pop()
				if !ok {
					return
				}
				runBatch(b, *timeout)
				b.p.mu.Lock()
				b.p.left--
				last := b.p.left == 0
				b.p.mu.Unlock()
				if last {
					done <- b.p
				}
			}
		}()
	}
	go func() {
		running.Wait()
		close(done)
	}()

	failed := false
	for p := range done {
		if report(p) {
			failed = true
		}
	}
	for _, p := range pkgs {
		for _, r := range p.results {
			took[p.path+" "+r.test] = r.took
		}
	}
	saveTimes(took)
	fmt.Printf("\n%d packages in %d processes, done in %.0fs\n", len(pkgs), *workers, time.Since(start).Seconds())
	if failed {
		os.Exit(1)
	}
}

// listPackages finds the packages with tests among the patterns.
func listPackages(patterns []string, tags string) ([]*pkg, error) {
	args := []string{"list", "-f", "{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}\t{{.Dir}}{{end}}"}
	if tags != "" {
		args = append(args, "-tags", tags)
	}
	cmd := proc.Command("go", append(args, patterns...)...)
	cmd.Stderr = os.Stderr
	b, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list: %w", err)
	}
	var pkgs []*pkg
	for line := range strings.Lines(string(b)) {
		f := strings.Split(strings.TrimSpace(line), "\t")
		if len(f) == 2 {
			pkgs = append(pkgs, &pkg{path: f[0], dir: f[1]})
		}
	}
	return pkgs, nil
}

// prepare builds a package's test binary, lists its top-level tests and
// cuts them into batches of about size seconds.
func prepare(p *pkg, bin, tags string, only *regexp.Regexp, took map[string]float64, size float64) ([]batch, error) {
	args := []string{"test", "-c", "-o", bin}
	if tags != "" {
		args = append(args, "-tags", tags)
	}
	if msg, err := proc.Command("go", append(args, p.path)...).CombinedOutput(); err != nil {
		return nil, errors.New(string(bytes.TrimSpace(msg)))
	}
	cmd := proc.Command(bin, "-test.list", ".")
	cmd.Dir = p.dir
	b, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("listing its tests: %w", err)
	}
	for _, name := range strings.Fields(string(b)) {
		if strings.HasPrefix(name, "Benchmark") || (only != nil && !only.MatchString(name)) {
			continue
		}
		p.tests = append(p.tests, name)
	}
	costOf := func(t string) float64 {
		if d, ok := took[p.path+" "+t]; ok {
			return d
		}
		return unknownTook
	}
	tests := append([]string(nil), p.tests...)
	// tests no run has timed are spread out: neighbours by name tend to be
	// slow together
	rand.New(rand.NewSource(1)).Shuffle(len(tests), func(i, j int) { tests[i], tests[j] = tests[j], tests[i] })
	sort.SliceStable(tests, func(i, j int) bool { return costOf(tests[i]) > costOf(tests[j]) })
	var bs []batch
	for _, t := range tests {
		c := costOf(t)
		placed := false
		for i := range bs {
			if bs[i].took+c <= size {
				bs[i].tests = append(bs[i].tests, t)
				bs[i].took += c
				placed = true
				break
			}
		}
		if !placed {
			bs = append(bs, batch{p: p, bin: bin, tests: []string{t}, took: c})
		}
	}
	p.left = len(bs)
	return bs, nil
}

// queue hands out the longest batch ready, waiting while binaries build.
type queue struct {
	mu     sync.Mutex
	ready  *sync.Cond
	h      batches
	closed bool
}

type batches []batch

func (h batches) Len() int           { return len(h) }
func (h batches) Less(i, j int) bool { return h[i].took > h[j].took }
func (h batches) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *batches) Push(x any)        { *h = append(*h, x.(batch)) }
func (h *batches) Pop() any {
	old := *h
	b := old[len(old)-1]
	*h = old[:len(old)-1]
	return b
}

func newQueue() *queue {
	q := &queue{}
	q.ready = sync.NewCond(&q.mu)
	return q
}

func (q *queue) push(bs ...batch) {
	q.mu.Lock()
	for _, b := range bs {
		heap.Push(&q.h, b)
	}
	q.mu.Unlock()
	q.ready.Broadcast()
}

func (q *queue) close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.ready.Broadcast()
}

func (q *queue) pop() (batch, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for q.h.Len() == 0 && !q.closed {
		q.ready.Wait()
	}
	if q.h.Len() == 0 {
		return batch{}, false
	}
	return heap.Pop(&q.h).(batch), true
}

var resultLine = lazyre.New(`^--- (PASS|FAIL|SKIP): (\S+) \(([0-9.]+)s\)`)

// runBatch runs one batch in a process of its own and records each test.
func runBatch(b batch, timeout time.Duration) {
	names := make([]string, len(b.tests))
	for i, t := range b.tests {
		names[i] = regexp.QuoteMeta(t)
	}
	cmd := proc.Command(b.bin, "-test.run", "^("+strings.Join(names, "|")+")$",
		"-test.v", "-test.paniconexit0", "-test.timeout", timeout.String())
	cmd.Dir = b.p.dir
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		b.p.record(nil, []failure{{test: strings.Join(b.tests, ", "), output: err.Error(), process: true}})
		return
	}
	text := out.String()
	var results []result
	var failures []failure
	seen := map[string]bool{}
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		m := resultLine.FindStringSubmatch(sc.Text())
		if m == nil {
			continue
		}
		var secs float64
		fmt.Sscan(m[3], &secs)
		seen[m[2]] = true
		results = append(results, result{test: m[2], took: secs})
		if m[1] == "FAIL" {
			failures = append(failures, failure{test: m[2], output: outputOf(text, m[2])})
		}
	}
	var unfinished []string
	for _, t := range b.tests {
		if !seen[t] {
			unfinished = append(unfinished, t)
		}
	}
	if err != nil && (len(failures) == 0 || len(unfinished) > 0) {
		// a panic, a timeout or a failing TestMain: the process ended
		// before its tests said how they went, the trace at its end
		failures = append(failures, failure{
			test:    fmt.Sprintf("the process (%v; tests left unrun: %d)", err, len(unfinished)),
			output:  tail(text, 80),
			process: true,
		})
	}
	b.p.record(results, failures)
}

func (p *pkg) record(results []result, failures []failure) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.results = append(p.results, results...)
	p.failed = append(p.failed, failures...)
}

// outputOf is what one top-level test wrote: from its RUN line to its
// result line.
func outputOf(text, test string) string {
	from := strings.Index(text, "=== RUN   "+test+"\n")
	to := strings.Index(text, "--- FAIL: "+test+" ")
	if from < 0 || to < from {
		return tail(text, 80)
	}
	if end := strings.IndexByte(text[to:], '\n'); end >= 0 {
		to += end
	}
	return text[from:to]
}

func tail(text string, lines int) string {
	ls := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(ls) > lines {
		ls = append([]string{"…"}, ls[len(ls)-lines:]...)
	}
	return strings.Join(ls, "\n")
}

// report prints a package's result as go test does, and whether it failed.
func report(p *pkg) bool {
	if p.buildErr != "" {
		fmt.Printf("FAIL\t%s [build failed]\n%s\n", p.path, indent(p.buildErr))
		return true
	}
	sum := 0.0
	for _, r := range p.results {
		sum += r.took
	}
	if len(p.failed) == 0 {
		fmt.Printf("ok  \t%s\t%d tests, %.1fs of tests\n", p.path, len(p.results), sum)
		return false
	}
	n := 0
	for _, f := range p.failed {
		fmt.Printf("--- FAIL: %s\n%s\n", f.test, indent(f.output))
		if !f.process {
			n++
		}
	}
	fmt.Printf("FAIL\t%s\t%d of %d tests failed\n", p.path, n, len(p.tests))
	return true
}

func indent(s string) string {
	return "    " + strings.ReplaceAll(strings.TrimRight(s, "\n"), "\n", "\n    ")
}

func timesFile() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "magpie", "testshard.json")
}

func loadTimes() map[string]float64 {
	took := map[string]float64{}
	if b, err := os.ReadFile(timesFile()); err == nil {
		_ = json.Unmarshal(b, &took)
	}
	return took
}

func saveTimes(took map[string]float64) {
	f := timesFile()
	if f == "" {
		return
	}
	b, err := json.Marshal(took)
	if err == nil && os.MkdirAll(filepath.Dir(f), 0o755) == nil {
		_ = os.WriteFile(f, b, 0o644)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "testshard:", err)
	os.Exit(1)
}
