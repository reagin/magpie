package gateway

import (
	"os"
	"path/filepath"
	"time"

	"github.com/yetone/magpie/internal/gateway/wire"
)

// noteSigner records that provider by gave sig. A record that couldn't
// be written leaves the signature's giver unknown (signerOf).
func noteSigner(sig, by string) {
	if sig == "" || by == "" || sig == wire.GeminiSkipSignature {
		return
	}
	dir := wire.SigDir()
	path := filepath.Join(dir, wire.SigKey(sig)+wire.SignerExt)
	if b, err := os.ReadFile(path); err == nil && string(b) == by {
		now := time.Now()
		os.Chtimes(path, now, now)
		return
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return
	}
	_, werr := tmp.WriteString(by)
	cerr := tmp.Close()
	if werr != nil || cerr != nil || os.Rename(tmp.Name(), path) != nil {
		os.Remove(tmp.Name())
		return
	}
	wire.PruneSignatures(dir)
}

// signerOf is the id of the provider that gave sig, or "" when magpie
// doesn't know: a signature from before signers were kept, one whose
// record couldn't be written or read, or one a client made up.
func signerOf(sig string) string {
	if sig == "" || sig == wire.GeminiSkipSignature {
		return ""
	}
	path := filepath.Join(wire.SigDir(), wire.SigKey(sig)+wire.SignerExt)
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	now := time.Now()
	os.Chtimes(path, now, now)
	return string(b)
}

// foreignSignature says sig is known to come from a provider other than
// by. A signature whose giver isn't known goes as it did before signers
// were kept: dropping it would cost every conversation from before the
// upgrade its signatures on the very provider that gave them, and the
// one that can't read it says so (signatureRefused), which is answered
// by asking again without.
func foreignSignature(sig, by string) bool {
	from := signerOf(sig)
	return from != "" && from != by
}
