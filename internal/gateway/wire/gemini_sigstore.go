package wire

import (
	"crypto/sha256"
	"encoding/base64"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/settings"
)

// sigStore keeps Gemini's thought signatures that a tool call's id refers
// to (#2411), one file per signature under magpie's folder, named by its
// hash: the same signature is one file however often it comes, and two
// magpies writing it write the same bytes. A file is written whole
// (temp-and-rename) so a reader never sees half of one. A signature not
// read for SigKeep is removed; its call then goes to Gemini as unsigned
// history, which Gemini takes.
const (
	sigKeyBytes = 12 // 16 base64url characters in the id
	SigKeep     = 90 * 24 * time.Hour
)

var (
	SigDir = func() string { return filepath.Join(settings.Dir(), "gemini-signatures") }

	sigPruneMu   sync.Mutex
	sigPrunedAt  time.Time
	SigPruneTick = time.Hour // a write lists the folder at most this often
)

func SigKey(sig string) string {
	h := sha256.Sum256([]byte(sig))
	return base64.RawURLEncoding.EncodeToString(h[:sigKeyBytes])
}

// KeepSignature stores sig and gives the key an id refers to it by, or ""
// when it couldn't be stored: the id then carries the signature itself.
func KeepSignature(sig string) string {
	key, dir := SigKey(sig), SigDir()
	path := filepath.Join(dir, key)
	if b, err := os.ReadFile(path); err == nil && string(b) == sig {
		now := time.Now()
		os.Chtimes(path, now, now)
		return key
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ""
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return ""
	}
	_, werr := tmp.WriteString(sig)
	cerr := tmp.Close()
	if werr != nil || cerr != nil || os.Rename(tmp.Name(), path) != nil {
		os.Remove(tmp.Name())
		return ""
	}
	PruneSignatures(dir)
	return key
}

// KeptSignature is the signature stored under key, or "" when magpie no
// longer has it or its file doesn't hash to key.
func KeptSignature(key string) string {
	if len(key) != base64.RawURLEncoding.EncodedLen(sigKeyBytes) {
		return ""
	}
	if _, err := base64.RawURLEncoding.DecodeString(key); err != nil {
		return ""
	}
	path := filepath.Join(SigDir(), key)
	b, err := os.ReadFile(path)
	if err != nil || len(b) == 0 || SigKey(string(b)) != key {
		return ""
	}
	now := time.Now()
	os.Chtimes(path, now, now)
	return string(b)
}

// PruneSignatures removes, at most once per SigPruneTick, the signatures
// not read for SigKeep and temp files a write left behind.
func PruneSignatures(dir string) {
	sigPruneMu.Lock()
	if time.Since(sigPrunedAt) < SigPruneTick {
		sigPruneMu.Unlock()
		return
	}
	sigPrunedAt = time.Now()
	sigPruneMu.Unlock()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || e.IsDir() {
			continue
		}
		age := time.Since(info.ModTime())
		if age > SigKeep || (e.Name()[0] == '.' && age > time.Hour) {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// Which provider gave a signature (a reply's tool call or text): a
// signature goes back only to the provider that gave it (ownSignatures).
// Vertex AI and AI Studio serve the same Gemini models, and a routing
// group of both falls over from one to the other mid-conversation; the
// other answers a signature it didn't give with 400 "Corrupted thought
// signature" (mimi001234 on Discord). It is kept beside the signature,
// <key>.by, the provider's id in it, keyed by the signature's hash, so
// it reads the same whichever way the signature came back: in a call's
// id, in extra_content, or in a Gemini client's own thoughtSignature.
const SignerExt = ".by"
