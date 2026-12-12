package claude

import (
	"maps"

	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// One is a Claude-format main file and its parse, as ccFamily judges it.
type One struct {
	F  *store.File // in the files ccFamily was given
	St *store.State
}

var Forked = []byte(`"forkedFrom":{`)

// Join is copies and branches (ccFamily) in one map, each by the key of
// the session whose file holds what it shares: what ccCopyStates reads.
func Join(copies, branches map[string]string) map[string]string {
	if len(branches) == 0 {
		return copies
	}
	out := make(map[string]string, len(copies)+len(branches))
	maps.Copy(out, copies)
	maps.Copy(out, branches)
	return out
}

// RestMemo is, for each copy's own file, what it holds that the session
// it is kept in doesn't (ccRest), while neither file has changed. Under mu.
var RestMemo = map[string]*RestOf{}

type RestOf struct {
	Size, Mod   int64
	Keeper      string
	Ksize, Kmod int64
	St          *store.State
	// ids is the uuids of the messages st was read from (uuidKey), nil
	// when not known: while the copy stays as it is and the keeper only
	// grows, st stands as long as the keeper holds none of them. Kept on
	// disk with st (cc-rest-ids.bin).
	Ids [][16]byte
}

// UUIDMemo is each file's message uuids as ccUUIDsOf read them, kept
// while the file is one of a pair that start alike. Under mu.
var UUIDMemo = map[string]*UUIDs{}

type UUIDs struct {
	Size, Mod, Off int64
	Set            store.UUIDSet
	Hash           store.Digest // store.PrefixHash of the file up to off
	// forked is the session its messages say they were copied from
	// (forkedFrom, which /branch writes on each), "" for none
	Forked string
}
