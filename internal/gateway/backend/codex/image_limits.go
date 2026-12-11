package codex

import (
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
)

// ImageLimitName is a limit id of the image allowance: imagegen_premium,
// image_gen, as x-codex-active-limit or a header family names it.
func ImageLimitName(name string) bool {
	n := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(name)), "-", "_")
	return strings.HasPrefix(n, "imagegen") || strings.HasPrefix(n, "image_gen")
}

// ImageFamily is a header of a limit's own family's window
// (x-imagegen-premium-primary-window-minutes), with the limit's name.
var ImageFamily = lazyre.New(`^x-(.+)-(?:primary|secondary)-window-minutes$`)

// ImageHeard is the image window each ChatGPT account's last reply
// told, by agent (as its usage is read)/lower-cased user.
var ImageHeard = struct {
	sync.Mutex
	M map[string]provider.CodexLimit
}{M: map[string]provider.CodexLimit{}}

// ImageHeardOf is the image window a reply last told of agent's account
// user, while it has not renewed: one with no reset said, or one past
// it, tells nothing of now.
func ImageHeardOf(agent, user string, now time.Time) (provider.CodexLimit, bool) {
	ImageHeard.Lock()
	l, ok := ImageHeard.M[agent+"/"+strings.ToLower(user)]
	ImageHeard.Unlock()
	return l, ok && l.Resets.After(now)
}
