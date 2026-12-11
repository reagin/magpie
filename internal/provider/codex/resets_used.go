package codex

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/platform/filelock"
	"github.com/yetone/magpie/internal/settings"
)

// Why a reset was used: by itself as the account's week was used up and no
// other account could answer (AutoUseCodexReset), by itself as it was about
// to run out unused (SpendExpiringCodexResets), or by hand from the Usage
// page, the panel or the CLI (UseCodexReset).
const (
	ResetUsedWeek     = "week"
	ResetUsedExpiring = "expiring"
	ResetUsedByHand   = "hand"
)

// ResetUse is one reset magpie spent on an account.
type ResetUse struct {
	User    string    `json:"user"`
	At      time.Time `json:"at"`
	Why     string    `json:"why"`
	Windows int       `json:"windows,omitempty"` // how many windows started again
}

var (
	// ResetsUsedKeep is how long a use is kept, and ResetsUsedMost how many
	// at most: enough to answer "did magpie use one?" a while later
	ResetsUsedKeep = 90 * 24 * time.Hour
	ResetsUsedMost = 200
	// resetsUsedShown is how many of an account's uses its card gets
	resetsUsedShown = 5
)

func ResetsUsedPath() string { return filepath.Join(settings.Dir(), "codex-resets-used.json") }

// ResetsUsedMu keeps the file to one writer at a time, across the magpies
// on the computer too: the gateway spends by itself, a terminal's magpie
// by hand.
var ResetsUsedMu = filelock.Mutex{Path: func() string { return ResetsUsedPath() + ".lock" }}

// ReadResetsUsed reads the file: none yet is no uses; one that can't be
// read or parsed is an error, never taken for none.
func ReadResetsUsed() ([]ResetUse, error) {
	b, err := os.ReadFile(ResetsUsedPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var us []ResetUse
	if err := json.Unmarshal(b, &us); err != nil {
		return nil, fmt.Errorf("%s: %w", ResetsUsedPath(), err)
	}
	return us, nil
}

// ResetsUsed is what magpie spent of the Codex account user's resets,
// newest first, resetsUsedShown at most; nil when none, or when the file
// can't be read.
func ResetsUsed(user string) []ResetUse {
	if user == "" {
		return nil
	}
	us, err := ReadResetsUsed()
	if err != nil {
		return nil
	}
	var out []ResetUse
	for i := len(us) - 1; i >= 0 && len(out) < resetsUsedShown; i-- {
		if strings.EqualFold(us[i].User, user) {
			out = append(out, us[i])
		}
	}
	return out
}
