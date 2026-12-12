package codex

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"os"
	"path/filepath"
	"sync"
	"unsafe"

	"github.com/yetone/magpie/internal/platform/appdir"
)

type pooledHMAC struct {
	h   hash.Hash
	key []byte
}

var hmacPool sync.Pool

var fingerprintKey struct {
	sync.Mutex
	path string
	key  []byte
}

// PromptDigest keeps prompt evidence comparable across restarts without
// publishing a guessable hash. The key stays in Magpie's local config directory.
func PromptDigest(prompt string) string { return codexFingerprint("prompt", prompt) }

func FingerprintWithHash(h hash.Hash, kind, text string) string {
	if text == "" || h == nil {
		return ""
	}
	h.Reset()
	if len(kind) > 0 {
		h.Write(unsafe.Slice(unsafe.StringData(kind), len(kind)))
	}
	var sep [1]byte
	h.Write(sep[:])
	h.Write(unsafe.Slice(unsafe.StringData(text), len(text)))
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	const prefix = "hmac-sha256:"
	var out [len(prefix) + sha256.Size*2]byte
	copy(out[:], prefix)
	hex.Encode(out[len(prefix):], sum[:])
	return string(out[:])
}

func codexFingerprint(kind, text string) string {
	if text == "" {
		return ""
	}
	key := TitleKey()
	if len(key) == 0 {
		return "" // unavailable private key: never fall back to an unkeyed hash
	}
	ph, _ := hmacPool.Get().(*pooledHMAC)
	if ph == nil || !bytes.Equal(ph.key, key) {
		ph = &pooledHMAC{h: hmac.New(sha256.New, key), key: bytes.Clone(key)}
	}
	out := FingerprintWithHash(ph.h, kind, text)
	hmacPool.Put(ph)
	return out
}

func TitleKey() []byte {
	path := filepath.Join(appdir.Config(), "codex-title-key")
	fingerprintKey.Lock()
	defer fingerprintKey.Unlock()
	if fingerprintKey.path == path && len(fingerprintKey.key) == 32 {
		return fingerprintKey.key
	}
	key, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		key = make([]byte, 32)
		if _, err = rand.Read(key); err != nil {
			return nil
		}
		if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return nil
		}
		// An exclusive create lets concurrent Magpie processes agree on one key.
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if os.IsExist(err) {
			key, err = os.ReadFile(path)
		} else if err == nil {
			_, err = file.Write(key)
			if closeErr := file.Close(); err == nil {
				err = closeErr
			}
		}
		if err != nil {
			return nil
		}
	} else if err != nil {
		return nil
	}
	if len(key) != 32 {
		return nil
	}
	fingerprintKey.path, fingerprintKey.key = path, key
	return key
}
