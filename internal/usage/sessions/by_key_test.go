package sessions

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// byKey groups as appending file by file did: the kept files of each
// session, in their order, and a group grown later doesn't write into
// another's files.
func TestByKeyGroupsAsAppending(t *testing.T) {
	var files []store.File
	for i := range 40 {
		files = append(files, store.File{Agent: []string{"codex", "claude"}[i%2], Key: fmt.Sprint("k", i%7), Path: fmt.Sprint("p", i)})
	}
	for _, keep := range []func(*store.File) bool{nil, func(f *store.File) bool { return f.Agent == "codex" }} {
		want := map[string][]store.File{}
		for _, f := range files {
			if keep == nil || keep(&f) {
				want[f.Key] = append(want[f.Key], f)
			}
		}
		got := byKey(files, keep)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("byKey = %v\nwant %v", got, want)
		}
		for k := range got {
			_ = append(got[k], store.File{Key: "grown", Path: "grown"})
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("after each group grew, byKey's groups = %v\nwant %v", got, want)
		}
	}
}
