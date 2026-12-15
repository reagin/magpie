package picture

// A request's inline images, kept apart from its text for the views that
// show the request again: the Routing card and the Sessions page
// (matrix0487 on Discord). Sending images to DeepSeek by file id (#5407)
// let a conversation go past the 64 MiB DeepSeek takes inline, and its
// bodies past what those views keep: a body over promptBodyMax lost the
// card's text and pictures, and one over conversationBodyMax its turn.
// Almost all of such a body is base64, so each view keeps it with every
// picture swapped for a short ref, and the card reads the picture back
// from Kept, in memory only and bounded, as the bodies are.
//
// A picture is kept while a body that names it is: each body that keeps
// a ref holds the picture (keptBody.images, lastArchived), and lets go of
// it when the body goes. A picture no kept body names can't be shown
// again, and stayed until keptImagesMax pushed it out: up to 128 MB of
// base64 for a day of screenshots, after the bodies naming them had gone.

import (
	"bytes"
	"container/list"
	"encoding/base64"
	"hash/maphash"
	"io"
	"strconv"
	"strings"
	"sync"
	"unsafe"
)

const (
	// Ref stands in a lean body for a picture's base64, followed by
	// its id in Kept; never sent anywhere, and not base64, so a
	// picture's checks never take it for one
	Ref = "magpie-image:"
	// LeanMin is the shortest string swapped: a smaller picture costs
	// less than its ref's bookkeeping
	LeanMin = 1 << 10
	// keptImagesMax is what the kept pictures take at most together, the
	// least recently used going first, held or not
	keptImagesMax = 128 << 20
)

type keptImage struct {
	id  int64
	sum uint64
	// Canonical base64 is stored decoded. Other spellings are kept verbatim.
	raw []byte
	b64 string
	// held is how many kept bodies name it; at 0 it goes
	held int
}

type keptImageStore struct {
	sync.Mutex
	bySum map[uint64]*list.Element
	byID  map[int64]*list.Element
	LRU   *list.List // front: the newest
	Size  int
	next  int64
}

var Kept = keptImageStore{bySum: map[uint64]*list.Element{}, byID: map[int64]*list.Element{}, LRU: list.New()}

var keptSeed = maphash.MakeSeed()

// keepImage keeps a picture's base64, held once more, giving its id; the
// same picture keeps one id. Whoever keeps the ref lets go of it
// (LetGo).
func keepImage(b64 []byte) int64 {
	return keepImageSum(b64, maphash.Bytes(keptSeed, b64))
}

func keepImageSum(b64 []byte, sum uint64) int64 {
	k := &Kept
	k.Lock()
	var newImage *keptImage
	for {
		e := k.bySum[sum]
		k.Unlock()
		var match *keptImage
		if e != nil {
			// The payload is immutable, even if the entry is evicted here.
			if im := e.Value.(*keptImage); im.same(b64) {
				match = im
			}
		}
		if match == nil && newImage == nil {
			newImage = &keptImage{sum: sum, held: 1, raw: canonicalImageBytes(b64)}
			if newImage.raw == nil {
				newImage.b64 = string(b64)
			}
		}
		k.Lock()
		if k.bySum[sum] != e {
			continue
		}
		if match != nil {
			match.held++
			k.LRU.MoveToFront(e)
			k.Unlock()
			return match.id
		}
		k.next++
		newImage.id = k.next
		added := k.LRU.PushFront(newImage)
		k.byID[newImage.id] = added
		if e == nil {
			k.bySum[sum] = added
		}
		k.Size += newImage.size()
		for k.Size > keptImagesMax && k.LRU.Len() > 1 {
			k.drop(k.LRU.Back())
		}
		k.Unlock()
		return newImage.id
	}
}

func canonicalImageBytes(b64 []byte) []byte {
	if len(b64)%4 != 0 {
		return nil
	}
	raw := make([]byte, base64.StdEncoding.DecodedLen(len(b64)))
	n, err := base64.StdEncoding.Strict().Decode(raw, b64)
	// Strict rejects nonzero padding bits. Comparing encoded length also
	// rejects CR and LF, which the strict decoder accepts.
	if err != nil || base64.StdEncoding.EncodedLen(n) != len(b64) {
		return nil
	}
	return raw[:n:n]
}

// Track the same encoded byte budget so eviction keeps the same pictures.
func (im *keptImage) size() int {
	return base64.StdEncoding.EncodedLen(len(im.raw)) + len(im.b64)
}

func (im *keptImage) same(b64 []byte) bool {
	if im.raw == nil {
		return im.b64 == string(b64)
	}
	if im.size() != len(b64) {
		return false
	}
	var buf [4096]byte
	const step = len(buf) / 4 * 3
	for at := 0; at < len(im.raw); at += step {
		part := im.raw[at:min(at+step, len(im.raw))]
		n := base64.StdEncoding.EncodedLen(len(part))
		base64.StdEncoding.Encode(buf[:n], part)
		offset := at / 3 * 4
		if !bytes.Equal(buf[:n], b64[offset:offset+n]) {
			return false
		}
	}
	return true
}

// drop takes a kept picture out; Kept is held.
func (k *keptImageStore) drop(e *list.Element) {
	im := e.Value.(*keptImage)
	k.LRU.Remove(e)
	if k.bySum[im.sum] == e {
		delete(k.bySum, im.sum)
	}
	delete(k.byID, im.id)
	k.Size -= im.size()
}

// Hold holds the pictures ids name once more, for a reader of a
// body that names them while the body may go; those gone already are
// left so.
func Hold(ids []int64) {
	if len(ids) == 0 {
		return
	}
	k := &Kept
	k.Lock()
	defer k.Unlock()
	for _, id := range ids {
		if e, ok := k.byID[id]; ok {
			e.Value.(*keptImage).held++
		}
	}
}

// LetGo lets go of the pictures ids name once each, as keepImage or
// Hold held them; one no body holds any more goes.
func LetGo(ids []int64) {
	if len(ids) == 0 {
		return
	}
	k := &Kept
	k.Lock()
	defer k.Unlock()
	for _, id := range ids {
		e, ok := k.byID[id]
		if !ok {
			continue // pushed out past keptImagesMax
		}
		im := e.Value.(*keptImage)
		if im.held--; im.held <= 0 {
			k.drop(e)
		}
	}
}

// KeptOf is the base64 of the picture a ref names; false when it
// has gone.
func KeptOf(ref string) (string, bool) {
	data, _, ok := KeptURL("", ref)
	return data, ok
}

// KeptURL joins head and the exact base64 the picture was sent with.
// Rewritten means the base64 was generated from raw and needs no alphabet check.
func KeptURL(head, ref string) (url string, rewritten, ok bool) {
	im := keptImageOf(ref)
	if im == nil {
		return "", false, false
	}
	if im.raw == nil {
		return head + im.b64, false, true
	}
	out := make([]byte, len(head)+im.size())
	base64.StdEncoding.Encode(out[copy(out, head):], im.raw)
	return unsafe.String(unsafe.SliceData(out), len(out)), true, true
}

// KeptReader reads the decoded picture. A legacy payload uses the same
// streaming decode as an inline image, which can return a usable header
// before reaching malformed data later in the payload.
func KeptReader(ref string) (io.Reader, bool) {
	im := keptImageOf(ref)
	if im == nil {
		return nil, false
	}
	if im.raw != nil {
		return bytes.NewReader(im.raw), true
	}
	return base64.NewDecoder(base64.StdEncoding, strings.NewReader(im.b64)), true
}

func keptImageOf(ref string) *keptImage {
	id, err := strconv.ParseInt(ref, 10, 64)
	if err != nil {
		return nil
	}
	k := &Kept
	k.Lock()
	defer k.Unlock()
	e, ok := k.byID[id]
	if !ok {
		return nil
	}
	k.LRU.MoveToFront(e)
	return e.Value.(*keptImage)
}

// imageMagicBytes is how a PNG, JPEG, GIF or WebP's base64 starts: an
// Anthropic or Gemini source's data, which carries no data: head.
var imageMagicBytes = [][]byte{
	[]byte("iVBORw0KGg"),
	[]byte("/9j/"),
	[]byte("R0lGOD"),
	[]byte("UklGR"),
}

var stdBase64Byte = func() (t [256]bool) {
	for c := 'A'; c <= 'Z'; c++ {
		t[c] = true
	}
	for c := 'a'; c <= 'z'; c++ {
		t[c] = true
	}
	for c := '0'; c <= '9'; c++ {
		t[c] = true
	}
	t['+'], t['/'], t['='] = true, true, true
	return t
}()

func hasPrefixASCIIFold(b []byte, lower string) bool {
	if len(b) < len(lower) {
		return false
	}
	for i := range len(lower) {
		c := b[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lower[i] {
			return false
		}
	}
	return true
}

func hasSuffixASCIIFold(b []byte, lower string) bool {
	if len(b) < len(lower) {
		return false
	}
	return hasPrefixASCIIFold(b[len(b)-len(lower):], lower)
}

// imagePayload is where a JSON string's picture base64 starts: after a
// data:image/…;base64, head, or at 0 for bare base64 that starts as a
// picture does. False for anything else.
func imagePayload(s []byte) (int, bool) {
	at := 0
	if bytes.HasPrefix(s, []byte("data:")) {
		comma := bytes.IndexByte(s, ',')
		if comma < 0 {
			return 0, false
		}
		head := s[:comma]
		if !hasPrefixASCIIFold(head, "data:image/") || !hasSuffixASCIIFold(head, ";base64") {
			return 0, false
		}
		at = comma + 1
	} else {
		magic := false
		for _, m := range imageMagicBytes {
			if bytes.HasPrefix(s, m) {
				magic = true
				break
			}
		}
		if !magic {
			return 0, false
		}
	}
	if len(s)-at < LeanMin {
		return 0, false
	}
	for _, c := range s[at:] {
		if !stdBase64Byte[c] {
			return 0, false
		}
	}
	return at, true
}

// Lean is a JSON body with each inline picture's base64 swapped for
// a ref: kept in Kept for the card to draw again when keep, a bare
// ref otherwise (the Sessions page shows a picture as [image]). The body
// itself when it has none. Only JSON strings without escapes are read, so
// the body's shape is never changed. kept is the ids the lean body holds,
// one a ref, for whoever keeps it to let go of (LetGo).
func Lean(body []byte, keep bool) (lean []byte, kept []int64) {
	type replacement struct {
		start, end int
		ref        string
	}
	var room [8]replacement
	replacements := room[:0]
	size := len(body)
	for i := 0; i < len(body); {
		q := bytes.IndexByte(body[i:], '"')
		if q < 0 {
			break
		}
		i += q
		j, escaped := i+1, false
		closed := false
		for j < len(body) {
			k := bytes.IndexByte(body[j:], '"')
			if k < 0 {
				break
			}
			p := j + k
			bs := 0
			for b := p - 1; b > i && body[b] == '\\'; b-- {
				bs++
			}
			if bs > 0 {
				escaped = true
			}
			if bs%2 == 0 {
				j = p
				closed = true
				break
			}
			j = p + 1
		}
		if !closed {
			break
		}
		if s := body[i+1 : j]; !escaped && len(s) >= LeanMin {
			switch s[0] {
			case 'd', 'i', '/', 'R', 'U':
				if bytes.IndexByte(s, '\\') < 0 {
					if at, ok := imagePayload(s); ok {
						ref := Ref
						if keep {
							id := keepImage(s[at:])
							kept = append(kept, id)
							ref += strconv.FormatInt(id, 10)
						}
						start := i + 1 + at
						replacements = append(replacements, replacement{start: start, end: j, ref: ref})
						size += len(ref) - (j - start)
					}
				}
			}
		}
		i = j + 1
	}
	if len(replacements) == 0 {
		return body, kept
	}
	// The view keeps the result, so size its backing storage to the text
	// and image references that remain.
	out := make([]byte, 0, size)
	last := 0
	for _, r := range replacements {
		out = append(out, body[last:r.start]...)
		out = append(out, r.ref...)
		last = r.end
	}
	return append(out, body[last:]...), kept
}
