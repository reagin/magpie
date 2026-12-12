package sessions

import (
	"encoding/json"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// decodeCache is the kept file b, in the binary form (cache_binary.go) or
// as json.Unmarshal reads the JSON one an older magpie wrote, with the files
// decoded on a few goroutines: one Unmarshal of a long history's 40MB took
// 320 to 440ms of every start (#3493). False when b isn't valid JSON, is of
// another version or zone, or a file's parse doesn't decode.
func decodeCache(b []byte, zone string) (map[string]*store.State, bool) {
	if isBinaryCache(b) {
		return decodeCacheBinary(b, zone)
	}
	if !gjson.ValidBytes(b) {
		return nil, false
	}
	// b is never changed, and nothing read from it is kept but cloned keys
	s := unsafe.String(unsafe.SliceData(b), len(b))
	head := gjson.GetMany(s, "version", "zone", "files", "parsers")
	if head[0].Type != gjson.Number || !readsVersion(int(head[0].Int())) || head[1].String() != zone || !head[2].IsObject() {
		return nil, false
	}
	was := map[string]int{}
	head[3].ForEach(func(k, v gjson.Result) bool {
		was[k.String()] = int(v.Int())
		return true
	})
	var keys, raws []string
	head[2].ForEach(func(k, v gjson.Result) bool {
		keys = append(keys, strings.Clone(k.String()))
		raws = append(raws, v.Raw)
		return true
	})
	parsed := make([]*store.State, len(raws))
	var bad atomic.Bool
	one := func(i int) {
		if json.Unmarshal(unsafe.Slice(unsafe.StringData(raws[i]), len(raws[i])), &parsed[i]) != nil {
			bad.Store(true)
		} else if parsed[i] != nil {
			parsed[i].Share()
		}
	}
	if workers := min(runtime.GOMAXPROCS(0), 8, len(raws)/256); workers < 2 {
		for i := range raws {
			one(i)
		}
	} else {
		var next atomic.Int64
		var wg sync.WaitGroup
		for range workers {
			wg.Go(func() {
				for {
					i := int(next.Add(64)) - 64
					if i >= len(raws) || bad.Load() {
						return
					}
					for j := i; j < min(i+64, len(raws)); j++ {
						one(j)
					}
				}
			})
		}
		wg.Wait()
	}
	if bad.Load() {
		return nil, false
	}
	files := make(map[string]*store.State, len(keys))
	for i, k := range keys {
		files[k] = parsed[i] // a key given twice is its last, as Unmarshal has it
	}
	return keepCurrent(files, was, int(head[0].Int())), true
}

// keepCurrent is files without the parses made by another version of
// their agent's parser than parseVersions, which are read again; was is
// parseVersions as files were kept, and version cacheVersion as they
// were. A file kept at cacheBeforePeaks is read again only when it holds
// a model billed by the hour.
func keepCurrent(files map[string]*store.State, was map[string]int, version int) map[string]*store.State {
	// a parse of no named agent stands only when no agent's version moved
	unnamed := true
	for a, v := range was {
		unnamed = unnamed && parseVersions[a] == v
	}
	for a, v := range parseVersions {
		unnamed = unnamed && was[a] == v
	}
	for k, p := range files {
		if p != nil && (p.Agent == "" && !unnamed || p.Agent != "" && was[p.Agent] != parseVersions[p.Agent] ||
			version == cacheBeforePeaks && hourBilledIn(p)) {
			delete(files, k)
		}
	}
	return files
}
