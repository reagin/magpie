package picture

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/gif"
	"io"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestKeptPicturePreservesItsBase64(t *testing.T) {
	raw := bytes.Repeat([]byte{12, 23, 34}, 4096)
	raw = append(raw, 255)
	canonical := base64.StdEncoding.EncodeToString(raw)
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	last := len(canonical) - 3
	lowBits := canonical[:last] + string(alphabet[strings.IndexByte(alphabet, canonical[last])|1]) + "=="
	for _, tc := range []struct {
		name, data string
		canonical  bool
	}{
		{"canonical", canonical, true},
		{"nonzero trailing bits", lowBits, false},
		{"missing padding", strings.TrimRight(canonical, "="), false},
		{"wrapped", canonical[:76] + "\r\n" + canonical[76:], false},
		{"invalid suffix", canonical + "AAAA====", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := keepImage([]byte(tc.data))
			defer LetGo([]int64{id})
			ref := strconv.FormatInt(id, 10)
			if got, rewritten, ok := KeptURL("head,", ref); !ok || rewritten != tc.canonical || got != "head,"+tc.data {
				t.Errorf("KeptURL returned %d bytes, rewritten=%t, found=%t", len(got), rewritten, ok)
			}
			r, ok := KeptReader(ref)
			if !ok {
				t.Fatal("retained picture is missing")
			}
			wantReader := base64.NewDecoder(base64.StdEncoding, strings.NewReader(tc.data))
			got, err := io.ReadAll(r)
			want, wantErr := io.ReadAll(wantReader)
			if !bytes.Equal(got, want) || (err == nil) != (wantErr == nil) {
				t.Errorf("reader returned %d bytes and %v, want %d bytes and %v", len(got), err, len(want), wantErr)
			}
			entry := keptImageOf(ref)
			if tc.canonical && (len(entry.raw) != len(raw) || len(entry.b64) != 0 || entry.size() != len(tc.data)) {
				t.Error("canonical base64 should use raw storage and the original eviction budget")
			}
		})
	}
}

func TestKeptPictureReadsHeaderBeforeMalformedSuffix(t *testing.T) {
	var imageData bytes.Buffer
	img := image.NewPaletted(image.Rect(0, 0, 2, 3), color.Palette{color.Black})
	if err := gif.Encode(&imageData, img, nil); err != nil {
		t.Fatal(err)
	}
	imageData.Write(make([]byte, 4096))
	const head = "data:image/gif;base64,"
	data := base64.StdEncoding.EncodeToString(imageData.Bytes()) + "===="
	_, ids := Lean([]byte(`{"url":"`+head+data+`"}`), true)
	defer LetGo(ids)
	if len(ids) != 1 {
		t.Fatal("legacy data did not get a ref")
	}
	ref := strconv.FormatInt(ids[0], 10)
	r, ok := KeptReader(ref)
	if !ok {
		t.Fatal("retained image is missing")
	}
	cfg, _, err := image.DecodeConfig(r)
	if err != nil || cfg.Width != 2 || cfg.Height != 3 {
		t.Fatalf("image header returned %v, %v", cfg, err)
	}
	if got, ok := KeptOf(ref); !ok || got != data {
		t.Error("legacy image was not returned byte for byte")
	}
}

func TestKeptPicturesCompareHashCollisions(t *testing.T) {
	a, b := []byte("YWJj"), []byte("ZGVm")
	idA := keepImageSum(a, 0)
	idB := keepImageSum(b, 0)
	defer LetGo([]int64{idA, idB})
	if idA == idB {
		t.Fatal("distinct pictures sharing a hash were merged")
	}
	for id, want := range map[int64][]byte{idA: a, idB: b} {
		if got, ok := KeptOf(strconv.FormatInt(id, 10)); !ok || got != string(want) {
			t.Errorf("ref %d returned %q, found=%t", id, got, ok)
		}
	}
}

func TestConcurrentKeptPicturesShareTheirReference(t *testing.T) {
	data := []byte(strings.Repeat("YWJj", 4096))
	id := keepImage(data)
	defer LetGo([]int64{id})
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			for range 40 {
				got := keepImage(data)
				if got != id {
					t.Errorf("duplicate ref %d, want %d", got, id)
				}
				LetGo([]int64{got})
			}
		})
	}
	workers.Wait()
}
