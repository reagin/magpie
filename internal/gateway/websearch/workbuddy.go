package websearch

import (
	"crypto/rand"
	"encoding/hex"

	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/provider"
)

// WorkBuddyPath is where a WorkBuddy site's search service is, and
// WorkBuddyResults how many results its client asks for.
const (
	WorkBuddyPath    = "/agenttool/v1/search"
	WorkBuddyResults = 5
)

// WorkBuddySearches is whether p is a WorkBuddy plan that searches for its models.
func WorkBuddySearches(p provider.Provider) bool { return media.DrawsWorkBuddy(p) }

// WorkBuddyID is a request id as WorkBuddy's client makes them: a UUID's
// hex without its dashes.
func WorkBuddyID() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
