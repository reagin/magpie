package fastjson

import (
	"sync"
	"unsafe"
)

// ValidWithin reports whether an extracted JSON value lies in a held body
// already checked as valid. Callers must have extracted an entire value.
func ValidWithin(raw []byte) bool {
	body := heldBodyContaining(raw)
	if body == nil {
		return false
	}
	heldBodies.Lock()
	facts, ok := heldBodies.long[unsafe.SliceData(body)]
	heldBodies.Unlock()
	return ok && facts.Valid && facts.N == len(body)
}

func heldBodyContaining(raw []byte) []byte {
	l := heldBodies.list.Load()
	if l == nil || len(raw) == 0 {
		return nil
	}
	p := uintptr(unsafe.Pointer(unsafe.SliceData(raw)))
	for _, body := range *l {
		start := uintptr(unsafe.Pointer(unsafe.SliceData(body)))
		if start <= p && p+uintptr(len(raw)) <= start+uintptr(len(body)) {
			return body
		}
	}
	return nil
}

type heldStringSpan struct {
	start *byte
	size  int
}

type heldString struct {
	sync.Once
	value string
	valid bool
}

func heldUnquote(raw []byte) (string, bool) {
	if heldBodies.list.Load() == nil {
		return Unquote(raw)
	}
	heldBodies.Lock()
	body := heldBodyContaining(raw)
	if body == nil {
		heldBodies.Unlock()
		return Unquote(raw)
	}
	key := unsafe.SliceData(body)
	text := heldBodies.text[key]
	if text == nil {
		if heldBodies.text == nil {
			heldBodies.text = make(map[*byte]map[heldStringSpan]*heldString)
		}
		text = make(map[heldStringSpan]*heldString)
		heldBodies.text[key] = text
	}
	span := heldStringSpan{unsafe.SliceData(raw), len(raw)}
	entry := text[span]
	if entry == nil {
		entry = new(heldString)
		text[span] = entry
	}
	heldBodies.Unlock()
	entry.Do(func() { entry.value, entry.valid = Unquote(raw) })
	return entry.value, entry.valid
}
