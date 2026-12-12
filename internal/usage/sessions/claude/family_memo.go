package claude

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// FamilyVersion changes when a group would be judged otherwise, so what
// an older magpie kept is judged again.
const FamilyVersion = 1

// FamilyOut is what a group of files came to: of its keys, those that
// are copies and the one each is kept in, and those that are branches and
// the session each is a branch of.
type FamilyOut struct {
	Copies   map[string]string `json:"c,omitempty"`
	Branches map[string]string `json:"b,omitempty"`
	Seen     int64             `json:"s"` // the day (Unix) it was last used
}

type FamilyFile struct {
	Version int                   `json:"version"`
	Groups  map[string]*FamilyOut `json:"groups"`
}

// Families is what each group came to, by GroupSig, as kept in
// ccFamiliesPath. Under mu.
var Families struct {
	Path   string // where it was read from: another HOME's is read anew
	Groups map[string]*FamilyOut
	Dirty  bool
}

// ccFamilyKeep is how many days a group kept and not used again stays.
const ccFamilyKeep = 30

// GroupSig names a group by what judging it reads of each of its files:
// key, path, size, change time, and the parse's first and last message and
// start. Of two groups with one name, each file is the same.
func GroupSig(g []One) string {
	lines := make([]string, len(g))
	for i, o := range g {
		m := o.St.More()
		lines[i] = o.F.Key + "\x00" + o.F.Path + "\x00" + strconv.FormatInt(o.F.Size, 10) + "\x00" +
			strconv.FormatInt(o.F.Mod.UnixNano(), 10) + "\x00" + m.Root + "\x00" + m.Leaf + "\x00" +
			strconv.FormatInt(o.St.Start.UnixNano(), 10)
	}
	slices.Sort(lines)
	h := sha256.New()
	for _, l := range lines {
		h.Write([]byte(l))
		h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

func ccToday() int64 { return time.Now().Unix() / 86400 }

// FamilyKept is what the group named sig came to when it was judged, nil
// when it wasn't kept.
func FamilyKept(sig string) *FamilyOut {
	o := Families.Groups[sig]
	if o != nil {
		if d := ccToday(); o.Seen != d {
			o.Seen, Families.Dirty = d, true
		}
	}
	return o
}

// FamilyKeepOut keeps what the group named sig came to.
func FamilyKeepOut(sig string, copies, branches map[string]string) {
	Families.Groups[sig] = &FamilyOut{Copies: copies, Branches: branches, Seen: ccToday()}
	Families.Dirty = true
}

// keptWriter puts the writes of one kept file in order: one encoded
// before the last written is not written over it.
type keptWriter struct {
	sync.Mutex
	made, wrote    int // generations: under mu, and under the Mutex
	sync.WaitGroup     // the writes under way, which saved waits for
}

// Write writes b to p behind the caller, who holds mu.
func (w *keptWriter) Write(p string, b []byte) {
	w.made++
	gen := w.made
	w.Add(1)
	go func() {
		defer w.Done()
		w.Lock()
		defer w.Unlock()
		if gen < w.wrote {
			return
		}
		w.wrote = gen
		writeFileAtomic(p, b)
	}()
}

var FamilyWrites, RestWrites keptWriter

// FamiliesSave writes what was kept when something changed, groups not
// used for ccFamilyKeep days left out. Encoded under mu; written behind
// it, through a temp file renamed over the last.
func FamiliesSave() {
	if !Families.Dirty {
		return
	}
	Families.Dirty = false
	old := ccToday() - ccFamilyKeep
	for k, o := range Families.Groups {
		if o.Seen < old {
			delete(Families.Groups, k)
		}
	}
	b, err := json.Marshal(FamilyFile{Version: FamilyVersion, Groups: Families.Groups})
	if err != nil {
		return
	}
	FamilyWrites.Write(Families.Path, b)
}

// writeFileAtomic writes b to p through a temp file renamed over it.
func writeFileAtomic(p string, b []byte) {
	dir := filepath.Dir(p)
	if os.MkdirAll(dir, 0o755) != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(p)+"-*")
	if err != nil {
		return
	}
	_, err = tmp.Write(b)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil || os.Rename(tmp.Name(), p) != nil {
		os.Remove(tmp.Name())
	}
}

var RestKept struct {
	Path  string // where RestMemo was read from
	Dirty bool   // RestMemo changed since
}

// RestKey names a rest by both files as they were when it was read.
func RestKey(copyPath string, m *RestOf) string {
	return copyPath + "\x00" + m.Keeper + "\x00" + strconv.FormatInt(m.Size, 10) + "\x00" +
		strconv.FormatInt(m.Mod, 10) + "\x00" + strconv.FormatInt(m.Ksize, 10) + "\x00" + strconv.FormatInt(m.Kmod, 10)
}

func ccFamiliesPath() string {
	return filepath.Join(filepath.Dir(store.CachePath()), "cc-families.json")
}

// FamiliesLoad reads what was kept, once for each place it is kept in.
// A file that can't be read or parsed is nothing kept: the groups are
// judged by reading their files, as they were before.
func FamiliesLoad() {
	p := ccFamiliesPath()
	if Families.Path == p && Families.Groups != nil {
		return
	}
	Families.Path, Families.Groups, Families.Dirty = p, map[string]*FamilyOut{}, false
	b, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var f FamilyFile
	if json.Unmarshal(b, &f) != nil || f.Version != FamilyVersion || f.Groups == nil {
		return
	}
	Families.Groups = f.Groups
}

// FamiliesForget lets what was read of the kept groups and rests go,
// as a new start has none of it; what is on disk stays. Under mu.
func FamiliesForget() {
	FamilyWrites.Wait()
	RestWrites.Wait()
	Families.Path, Families.Groups, Families.Dirty = "", nil, false
	RestKept.Path, RestKept.Dirty = "", false
	clear(RestMemo)
	UUIDWait()
	RestIDWrites.Wait()
	clear(UUIDMemo)
	clear(UUIDDirty)
	UUIDPruned = ""
}

func RestPath() string { return filepath.Join(filepath.Dir(store.CachePath()), "cc-rest.json") }
