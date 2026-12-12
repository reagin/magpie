package codex

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/yetone/magpie/internal/platform/appdir"
)

func TestCodexFingerprintsPrivateAndPersistent(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	const prompt = "hello"
	first := PromptDigest(prompt)
	sum := sha256.Sum256([]byte(prompt))
	if first == "" || first == hex.EncodeToString(sum[:]) || first == TitleDigest(prompt) {
		t.Fatal("fingerprint was unkeyed or not separated from title evidence")
	}
	path := filepath.Join(appdir.Config(), "codex-title-key")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("private key permissions: %o", info.Mode().Perm())
	}
	// Simulate restart, then a second installation with the same short prompt.
	fingerprintKey.Lock()
	fingerprintKey.key = nil
	fingerprintKey.Unlock()
	if PromptDigest(prompt) != first {
		t.Fatal("restart changed evidence")
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if second := PromptDigest(prompt); second == "" || second == first {
		t.Fatal("different installations shared prompt fingerprints")
	}
}

func TestCodexFingerprintsConcurrentFirstUse(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var wg sync.WaitGroup
	results := make([]string, 32)
	for i := range results {
		wg.Go(func() { results[i] = PromptDigest("first request") })
	}
	wg.Wait()
	for _, result := range results {
		if result == "" || result != results[0] {
			t.Fatal("concurrent requests used different private keys")
		}
	}
}

func TestCodexFingerprintsFailClosed(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	path := filepath.Join(appdir.Config(), "codex-title-key")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("invalid key"), 0600); err != nil {
		t.Fatal(err)
	}
	if PromptDigest("hello") != "" || TitleDigest("hello") != "" {
		t.Fatal("invalid private key produced public evidence")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if PromptDigest("hello") != "" {
		t.Fatal("unreadable key produced evidence")
	}
}
