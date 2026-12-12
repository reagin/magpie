package sessions

import (
	"bytes"
	"reflect"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// TestStateMoreZeroKnowsEveryField: a StateMore with any one field set is
// not zero, so a parse or a decode never drops what it holds; a field
// added to StateMore and not to zero() fails here.
func TestStateMoreZeroKnowsEveryField(t *testing.T) {
	if !(*store.StateMore)(nil).Zero() || !(&store.StateMore{}).Zero() {
		t.Fatal("an empty StateMore isn't zero")
	}
	typ := reflect.TypeFor[store.StateMore]()
	for i := range typ.NumField() {
		var m store.StateMore
		f := reflect.ValueOf(&m).Elem().Field(i)
		switch f.Kind() {
		case reflect.String:
			f.SetString("x")
		case reflect.Bool:
			f.SetBool(true)
		case reflect.Slice:
			f.Set(reflect.MakeSlice(f.Type(), 1, 1))
		case reflect.Map:
			f.Set(reflect.MakeMap(f.Type()))
			f.SetMapIndex(reflect.New(f.Type().Key()).Elem(), reflect.New(f.Type().Elem()).Elem())
		case reflect.Pointer:
			f.Set(reflect.New(f.Type().Elem()))
		case reflect.Struct:
			if f.Type() != reflect.TypeFor[time.Time]() {
				t.Fatalf("%s: a struct field zero() can't be checked for", typ.Field(i).Name)
			}
			f.Set(reflect.ValueOf(time.Unix(1, 0)))
		default:
			t.Fatalf("%s: kind %s not set by this test", typ.Field(i).Name, f.Kind())
		}
		if m.Zero() || store.MoreOf(m) == nil {
			t.Errorf("%s set, and zero() says the StateMore is empty", typ.Field(i).Name)
		}
	}
}

// TestStateMoreReadsLeaveTheSharedEmptyOne: reading a state with no extra
// makes none and finds every field empty, and a write makes its own.
func TestStateMoreReadsLeaveTheSharedEmptyOne(t *testing.T) {
	s := &store.State{}
	if s.More().Named != "" || s.More().Agy != nil || s.StateMore != nil {
		t.Fatal("a read of an empty state made or found an extra")
	}
	s.Own().Named = "n"
	if s.StateMore == nil || s.More().Named != "n" || !store.NoMore.Zero() || (&store.State{}).More().Named != "" {
		t.Fatal("a write through own() reached the shared empty StateMore")
	}
}

// TestStateCloneOwnsItsMore: a clone's extra is its own, so growing the
// clone (as every parse after the first does) leaves the kept state alone.
func TestStateCloneOwnsItsMore(t *testing.T) {
	s := &store.State{StateMore: &store.StateMore{Named: "a", Convs: []string{"c1"}, CodexSpawnNames: map[string]string{"k": "v"}, Compacts: []string{"u"}}}
	c := s.Clone()
	if c.StateMore == s.StateMore {
		t.Fatal("the clone shares the kept state's StateMore")
	}
	c.Own().Named = "b"
	c.Own().Convs[0] = "c2"
	c.Own().CodexSpawnNames["k"] = "w"
	c.Own().Compacts = append(c.More().Compacts, "u2")
	if s.Named != "a" || s.Convs[0] != "c1" || s.CodexSpawnNames["k"] != "v" || len(s.Compacts) != 1 {
		t.Fatalf("a change to the clone reached the kept state: %+v", *s.StateMore)
	}
	if (&store.State{}).Clone().StateMore != nil {
		t.Fatal("a clone of a state with no extra made one")
	}
}

// TestCacheKeepsNoEmptyMore: a cache written with states that have no
// extra, or an empty one, reads back with none, and one with an extra
// reads back with it.
func TestCacheKeepsNoEmptyMore(t *testing.T) {
	c := cacheFile{Version: cacheVersion, Zone: "UTC", Parsers: parseVersions, Files: map[string]*store.State{
		"/a": {Agent: "claude", Size: 1, Title: "t"},
		"/b": {Agent: "claude", Size: 2, StateMore: &store.StateMore{}},
		"/c": {Agent: "claude", Size: 3, StateMore: &store.StateMore{Named: "named", Root: "r"}},
	}}
	var b bytes.Buffer
	if err := encodeCache(&b, c); err != nil {
		t.Fatal(err)
	}
	files, ok := decodeCache(b.Bytes(), "UTC")
	if !ok || len(files) != 3 {
		t.Fatalf("decode: %v %d", ok, len(files))
	}
	if files["/a"].StateMore != nil || files["/b"].StateMore != nil {
		t.Fatal("an empty extra was kept by the decode")
	}
	if m := files["/c"].StateMore; m == nil || m.Named != "named" || m.Root != "r" {
		t.Fatalf("an extra was lost: %+v", m)
	}
}
