package fastjson

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"unsafe"
)

func TestValidWithinRequiresCheckedHeldBody(t *testing.T) {
	for _, suffix := range []string{"}", ",}"} {
		body := []byte(`{"messages":[{"content":[{"text":"hi"}]}],"padding":"` + strings.Repeat("x", MemoMin) + `"` + suffix)
		const content = `[{"text":"hi"}]`
		start := bytes.Index(body, []byte(content))
		part := body[start : start+len(content)]
		release := HoldScoped(body, nil)
		if release == nil {
			t.Fatal("body is not held")
		}
		if ValidWithin(part) {
			t.Error("unchecked body vouched for its content")
		}
		if valid, want := Valid(body), suffix == "}"; valid != want || ValidWithin(part) != want {
			t.Errorf("body with suffix %q: validity %t, content trusted %t, want %t", suffix, valid, ValidWithin(part), want)
		}
		release()
		if ValidWithin(part) {
			t.Error("released body vouched for its content")
		}
	}
}

func TestHeldStringsReusedUntilRelease(t *testing.T) {
	value := strings.Repeat("中文 \"quoted\"\n", 400)
	quoted, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	const prefix = `{"text":`
	body := []byte(prefix + string(quoted) + `,"padding":"` + strings.Repeat("x", MemoMin) + `"}`)
	raw := body[len(prefix) : len(prefix)+len(quoted)]
	read := func() string {
		text, ok := FactStringView(raw)
		if !ok || text != value {
			t.Error("decoded string changed")
		}
		return text
	}
	readBefore := read()
	release := HoldScoped(body, nil)
	if release == nil {
		t.Fatal("body is not held")
	}
	var texts [8]string
	var workers sync.WaitGroup
	for i := range texts {
		workers.Go(func() { texts[i] = read() })
	}
	workers.Wait()
	release()
	ptr := unsafe.StringData(texts[0])
	for _, text := range texts[1:] {
		if unsafe.StringData(text) != ptr {
			t.Error("concurrent readers did not share one decoded string")
		}
	}
	if ptr == unsafe.StringData(readBefore) || ptr == unsafe.StringData(read()) {
		t.Error("decoded string reused outside the hold")
	}
	heldBodies.Lock()
	_, kept := heldBodies.text[unsafe.SliceData(body)]
	heldBodies.Unlock()
	if kept {
		t.Error("decoded strings outlived their hold")
	}
}
