package sessions

import (
	"bytes"
	"os"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/usage/sessions/claude"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// A group of Claude Code files that start alike is judged (ccFamily) by
// reading each one's message uuids: on every start, as what was read is
// kept in memory only, ~0.24 s of CPU and a uuid set a file for a history
// of forks (#2278). What a group comes to depends on nothing but its
// files, as they are and as their parses say they start and end, so it is
// kept, on disk, by those, and a group none of whose files changed is not
// read again.

// What a copy or branch holds that the file it is kept in doesn't (ccRest)
// is kept on disk as well: reading it needs the keeper's uuids, and each
// start read them again (~0.25 s of CPU, #2278). It is kept as the parses
// are (encodeCache), so one made in another time zone or by another
// version of the parser is read again.

// ccRestLoad reads the kept rests into claude.RestMemo, once for each place
// they are kept in. Under mu.
func ccRestLoad() {
	p := claude.RestPath()
	if claude.RestKept.Path == p {
		return
	}
	claude.RestKept.Path, claude.RestKept.Dirty = p, false
	b, err := os.ReadFile(p)
	if err != nil {
		return
	}
	files, ok := decodeCache(b, zone())
	if !ok {
		return
	}
	ids := map[string][][16]byte{}
	if b, err := os.ReadFile(claude.RestIDsPath()); err == nil {
		ids = claude.DecodeRestIDs(b)
	}
	for k, st := range files {
		f := strings.Split(k, "\x00")
		if len(f) != 6 || st == nil {
			continue
		}
		var n [4]int64
		bad := false
		for i := range n {
			v, err := strconv.ParseInt(f[2+i], 10, 64)
			n[i], bad = v, bad || err != nil
		}
		if bad {
			continue
		}
		if _, ok := claude.RestMemo[f[0]]; !ok {
			// ids known only when kept by the same key: nil is not known
			claude.RestMemo[f[0]] = &claude.RestOf{Size: n[0], Mod: n[1], Keeper: f[1], Ksize: n[2], Kmod: n[3], St: st, Ids: ids[k]}
		}
	}
}

// ccRestSave writes the rests when they changed. Encoded under mu, written
// behind it.
func ccRestSave() {
	claude.UUIDSave()
	if !claude.RestKept.Dirty || claude.RestKept.Path == "" {
		return
	}
	claude.RestKept.Dirty = false
	files := make(map[string]*store.State, len(claude.RestMemo))
	ids := map[string][][16]byte{}
	for p, m := range claude.RestMemo {
		k := claude.RestKey(p, m)
		files[k] = m.St
		if m.Ids != nil {
			ids[k] = m.Ids
		}
	}
	claude.RestIDWrites.Write(claude.RestIDsPath(), claude.EncodeRestIDs(ids))
	var b bytes.Buffer
	if encodeCache(&b, cacheFile{Version: cacheVersion, Zone: zone(), Parsers: parseVersions, Files: files}) != nil {
		return
	}
	claude.RestWrites.Write(claude.RestKept.Path, b.Bytes())
}
