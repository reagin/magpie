package provider

// A Codex account's week used up while its credits go down: a reset it
// spends by itself when the week runs out is spent then, from the reading
// that shows them going (shangyuan0818 on X). The gateway spends one
// before a request it relays goes on the account's credits, and on a 429
// (resetBeforeCredits, autoReset), but a request that never passes it —
// the Codex app or CLI signed in without magpie, another CODEX_HOME, a
// cloud task, another computer — spends the credits all the same, and no
// reset was spent while the readings showed the week at 100% and the
// credits falling for over an hour. Credits cost money and a reset is
// free, so a fall between two readings in the same used-up week is the
// sign: AutoUseCodexReset reads the week again and spends one, one a
// week at most, within the days range, as it does for a request.

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider/codex"
)

// noteWeekCredits keeps what a reading of the Codex account user said of
// its week and credits at now, and spends a reset (AutoUseCodexReset)
// when the credits left went down since the last reading in the same
// used-up week. left is nil when the reading didn't say them, or they are
// unlimited; nothing is spent then, nor without a reset held.
func noteWeekCredits(user string, windows []QuotaWindow, resets *codex.ResetCredits, left *float64, now time.Time) {
	key := strings.ToLower(strings.TrimSpace(user))
	if key == "" {
		return
	}
	week := weekUsedUp(windows, now)
	onCredits := false
	for _, w := range windows {
		onCredits = onCredits || w.Credits
	}
	codex.WeekCredits.Lock()
	defer codex.WeekCredits.Unlock()
	was, seen := codex.WeekCredits.M[key]
	if week == nil || !onCredits || left == nil || resets == nil || resets.Count <= 0 || !codex.AutoResetsWeek("codex", user) {
		if seen && !was.Spending {
			delete(codex.WeekCredits.M, key)
		}
		return
	}
	next := codex.WeekCreditsSeen{Week: *week, Left: *left, Spending: was.Spending}
	fell := seen && codex.SameWeek(was.Week, *week) && *left < was.Left
	if !fell || was.Spending {
		codex.WeekCredits.M[key] = next
		return
	}
	next.Spending = true
	codex.WeekCredits.M[key] = next
	goRead(func() {
		ctx, cancel := context.WithTimeout(context.Background(), codex.WeekCreditsTimeout)
		defer cancel()
		out, err := AutoUseCodexReset(ctx, user)
		switch {
		case err != nil:
			log.Printf("codex reset for %s not used, its credits going while its week is used up: %v", user, err)
		case out.Code == "reset":
			log.Printf("codex reset used for %s, its credits going while its week is used up: %s", user, out.Text())
		case out.Code != "":
			log.Printf("codex reset for %s not used, its credits going while its week is used up: %s", user, out.Text())
		}
		codex.WeekCredits.Lock()
		if s, ok := codex.WeekCredits.M[key]; ok {
			s.Spending = false
			codex.WeekCredits.M[key] = s
		}
		codex.WeekCredits.Unlock()
	})
}
