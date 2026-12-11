package media

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strconv"
	"time"

	"github.com/yetone/magpie/internal/provider"
)

// keyMark is the mark of the key p sends with, in the id of a video it
// started at its OpenAI-shaped videos API: the vendor keeps a video for the
// key that started it, so it is asked after on that key, whichever comes
// first now. "0" for a provider with no key (a local server); a plugin's
// account's signer, the vendor keeping it for that account.
func KeyMark(p provider.Provider) string {
	if p.IsPlugin() {
		return "a" + Signer(p)
	}
	if p.Key == "" {
		return "0"
	}
	return "k" + provider.KeyID(p.Key)
}

// customVideoID is the id of a video p started at its OpenAI-shaped videos
// API, by the vendor's id for it, which goes in base64 (it may hold dots).
func CustomVideoID(p provider.Provider, theirs string, t time.Time) string {
	return "video_" + p.ID + "." + base64.RawURLEncoding.EncodeToString([]byte(theirs)) + "." + strconv.FormatInt(t.Unix(), 10) + "." + KeyMark(p)
}

// videoID is the id of a video p is making for vendorID, started at t. It
// names the provider, the vendor's id, the start and whose sign-in started it.
func VideoID(p provider.Provider, vendorID string, t time.Time) string {
	return "video_" + p.ID + "." + vendorID + "." + strconv.FormatInt(t.Unix(), 10) + "." + Signer(p)
}

// signer is a short mark of the account p signs in as, so a video can be
// told from those of the account signed in before a switch.
func Signer(p provider.Provider) string {
	if p.Account == nil {
		return "0"
	}
	sum := sha256.Sum256([]byte(p.Account.User))
	return hex.EncodeToString(sum[:3])
}

// remoteVideoID is the id of a video another magpie (p) is making, by its
// id there: that has dots in it, so it goes in base64.
func remoteVideoID(p provider.Provider, theirs string, t time.Time) string {
	return VideoID(p, base64.RawURLEncoding.EncodeToString([]byte(theirs)), t)
}

// theirVideoID is the other magpie's id of a video, from remoteVideoID's.
func TheirVideoID(vendorID string) string {
	b, _ := base64.RawURLEncoding.DecodeString(vendorID)
	return string(b)
}
