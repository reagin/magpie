package copilot

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync"
)

// LapsedText is what a lapsed Copilot account's row says.
const LapsedText = "GitHub refused this Copilot sign-in; sign in again"

// TokenMark tells a GitHub token from another without keeping it.
func TokenMark(token string) string {
	sum := sha256.Sum256([]byte("copilot\x00" + token))
	return hex.EncodeToString(sum[:12])
}

// LapsedSeen is the Copilot accounts known marked lapsed, by
// accountKey: a request served on one clears its mark without reading
// logins.json at every request.
var (
	LapsedMu   sync.Mutex
	LapsedSeen = map[string]bool{}
)

var ErrUnchanged = errors.New("unchanged")
