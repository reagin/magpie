package gateway

import (
	"net/http"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/provider"
	providercodex "github.com/yetone/magpie/internal/provider/codex"
)

// ChatGPT's images API tells the image allowance of the account it drew on
// in every reply, a 200 as well as a 429 (#6412, hqqqqqqqh): it names the
// limit counted, x-codex-active-limit: imagegen_premium, and the window in
// the x-codex-primary-* headers (window-minutes 1440, reset-at), or, as
// Codex 0.160.1 reads it (codex-api rate_limits.rs, parse_all_rate_limits),
// in a family named for the limit: x-imagegen-premium-primary-*, or
// x-image-gen-primary-* for image_gen. That window is the image row's
// (provider.ImageLane), never the account's 5-hour or weekly one: it is
// kept apart from them (provider.NoteCodexLimits is never told it), and a
// chat reply that names an image limit tells no chat window either.

// codexImageHeaderLimit is the image window h tells: of the family named
// for the image limit first, else, when x-codex-active-limit names an
// image limit, of the x-codex-* family; false when it tells none.
func codexImageHeaderLimit(h http.Header, now time.Time) (providercodex.CodexLimit, bool) {
	var fams []string
	for k := range h {
		if m := codex.ImageFamily.FindStringSubmatch(strings.ToLower(k)); m != nil && m[1] != "codex" && codex.ImageLimitName(m[1]) {
			fams = append(fams, m[1])
		}
	}
	if codex.ImageLimitName(h.Get("x-codex-active-limit")) {
		fams = append(fams, "codex")
	}
	for _, fam := range fams {
		if ls := headerLimitsOf(h, "x-"+fam+"-", now); len(ls) > 0 {
			l := ls[0]
			for _, o := range ls[1:] {
				// of two windows, the fuller is the one that holds
				if o.Used > l.Used {
					l = o
				}
			}
			return l, true
		}
	}
	return providercodex.CodexLimit{}, false
}

func init() { provider.ImageHeard = codex.ImageHeardOf }

// heardCodexImage keeps the image window h tells of p's ChatGPT account.
func heardCodexImage(p provider.Provider, h http.Header) {
	if p.Account == nil || p.Account.Agent != "codex" || p.Account.User == "" || h == nil {
		return
	}
	l, ok := codexImageHeaderLimit(h, time.Now())
	if !ok {
		return
	}
	codex.ImageHeard.Lock()
	codex.ImageHeard.M[p.Account.UsageAgent()+"/"+strings.ToLower(p.Account.User)] = l
	codex.ImageHeard.Unlock()
}
