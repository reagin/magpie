package provider

// Codex rate-limit resets: credits a ChatGPT account is granted that each
// start its current usage windows again at once. The usage reading says
// how many the account holds; the credits' own endpoint says when they run
// out, and spends one. They are shown on the account's card so they aren't
// forgotten, and spent only when the user says so.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider/codex"
)

// codexResets is the resets an account holds, from the count its usage
// reading gave: nil when it holds none. When it does, the credits are
// asked when they run out, best effort — a failure leaves the count.
func codexResets(ctx context.Context, base, token, accountID string, count int) *codex.ResetCredits {
	if count <= 0 {
		return nil
	}
	out := &codex.ResetCredits{Count: count}
	wait := codex.ResetDetailsTimeout
	if d, ok := ctx.Value(codex.ResetDetailsWaitKey{}).(time.Duration); ok {
		wait = d
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	var w codex.ResetCreditsWire
	if err := accountJSON(ctx, base+"/wham/rate-limit-reset-credits", token, codexAccountHeaders(accountID), &w); err != nil {
		out.UntilUnread = true
	} else {
		out.Until = w.Soonest()
		// listed only when they are the ones counted: a list that says
		// otherwise isn't put on the card as if it were
		if each := w.Each(); len(each) == count {
			out.Each = each
		}
	}
	return out
}

// UseCodexReset spends one of the rate-limit resets of the Codex account
// user (the one Codex is signed in to when ""), starting its current
// usage windows again: the one that runs out first, so none that would
// last longer goes before it. It can't be undone: callers ask first. The
// account's usage is read afresh after, and the use is kept as one made by
// hand (ResetsUsed).
func UseCodexReset(ctx context.Context, user string) (codex.ResetOutcome, error) {
	return useCodexReset(ctx, user, codex.ResetUsedByHand)
}

// UseCodexResetCard is UseCodexReset spending the reset credit the user
// chose, of those ResetCredits.Each lists (01huadalang on Discord: one
// that lasts longer, kept for later, may be the one they want gone
// first). The account's resets are read again first: a credit no longer
// among those still to be used is never spent, nor any other in its
// place. credit "" is the one that runs out first.
func UseCodexResetCard(ctx context.Context, user, credit string) (codex.ResetOutcome, error) {
	return spendCodexReset(ctx, user, credit, codex.ResetUsedByHand)
}

// SpendCodexReset is a reset used by hand wherever it is asked: the Usage
// page's "Use a reset" and the gateway's RemoteCodexResetPath, for another
// magpie's card or an app holding a gateway key (#3850, prgrmrwy). It is
// UseCodexResetCard, then, when the windows started again, a wait of up
// to 10s for routing and the Providers page to know so (#1491).
func SpendCodexReset(ctx context.Context, user, credit string) (codex.ResetOutcome, error) {
	out, err := UseCodexResetCard(ctx, user, credit)
	if err != nil || out.Code != "reset" {
		return out, err
	}
	who := user
	if who == "" {
		who, _ = CodexSignedIn()
	}
	wait, done := context.WithTimeout(ctx, 10*time.Second)
	AwaitAllowance(wait, "codex", who)
	done()
	return out, nil
}

// useCodexReset is UseCodexReset, the use kept as made for why.
func useCodexReset(ctx context.Context, user, why string) (codex.ResetOutcome, error) {
	return spendCodexReset(ctx, user, "", why)
}

// spendCodexReset spends user's reset credit, the one that runs out first
// when credit is "", the use kept as made for why.
func spendCodexReset(ctx context.Context, user, credit, why string) (codex.ResetOutcome, error) {
	return spendCodexResetFor(ctx, user, credit, why, nil)
}

// spendWeekReset spends one of user's resets for its week, used up until
// week: none while the week renews soon and the reset would outlast it
// (codex.WaitsForWeek).
func spendWeekReset(ctx context.Context, user string, week *time.Time) (codex.ResetOutcome, error) {
	return spendCodexResetFor(ctx, user, "", codex.ResetUsedWeek, week)
}

// spendCodexResetFor is spendCodexReset, and for a week used up until week
// (nil: not known), none spent while the week is waited for.
func spendCodexResetFor(ctx context.Context, user, credit, why string, week *time.Time) (codex.ResetOutcome, error) {
	user, tok, accountID, err := codexUserToken(ViaLogin(ctx, "codex", user), user)
	if err != nil {
		return codex.ResetOutcome{}, err
	}
	ctx = ViaLogin(ctx, "codex", user) // through the account's own proxy
	base := strings.TrimSuffix(CodexBase, "/codex")
	// which of them to spend is named, as Codex itself does: left to the
	// vendor, it may be one that lasts longer
	var w codex.ResetCreditsWire
	if err := accountJSON(ctx, base+"/wham/rate-limit-reset-credits", tok, codexAccountHeaders(accountID), &w); err != nil {
		return codex.ResetOutcome{}, fmt.Errorf("couldn't read which reset runs out first, so none was used: %w", err)
	}
	if credit == "" {
		credit, _ = w.First()
		if credit == "" {
			return codex.ResetOutcome{Code: "no_credit"}, nil
		}
		if why == codex.ResetUsedWeek {
			// the soonest of those with the days left the user lets a
			// reset used by itself have (ResetDays)
			credit, _ = w.FirstWhere(func(t *time.Time) bool { return codex.ResetInDays(t, time.Now()) })
			if credit == "" {
				return codex.ResetOutcome{Code: codex.ResetNoneInDays}, nil
			}
		}
	} else if !w.Held(credit) {
		return codex.ResetOutcome{}, errors.New("that reset is no longer on the account, so none was used")
	}
	if why != codex.ResetUsedByHand && !codex.ResetInDays(w.ExpiresOf(credit), time.Now()) {
		// judged again here, at the spend: by itself, never one out of range
		return codex.ResetOutcome{Code: codex.ResetNoneInDays}, nil
	}
	if why == codex.ResetUsedWeek && codex.WaitsForWeek(week, w.ExpiresOf(credit), time.Now()) {
		// judged here, on the reset this spend picked, read just now
		return codex.ResetOutcome{Code: codex.ResetWeekRenews}, nil
	}
	out, err := consumeCodexReset(ctx, base, tok, accountID, credit, codex.NewRedeemID())
	if err != nil {
		return out, err
	}
	StaleAllowance("codex", user)
	if out.Code == "reset" {
		renewedNow("codex", user)
		// the reset is spent on the server, so the spend stays a success:
		// a record that can't be kept is named, never spent again (#5556)
		if err := noteResetUsed(user, why, out); err != nil {
			log.Printf("Codex reset of %s spent, but keeping the record of it failed: %v", user, err)
		}
	}
	subscriptionUsageCache.Lock()
	subscriptionUsageCache.at = time.Time{}
	subscriptionUsageCache.data = nil
	subscriptionUsageCache.Unlock()
	// the menu bar reads the account afresh now, not at its next tick (#2357)
	toldUsage()
	return out, nil
}

// codexUserToken signs in as the Codex account user: the one Codex itself
// is signed in to, or one magpie keeps — and says which it was.
func codexUserToken(ctx context.Context, user string) (who, tok, accountID string, err error) {
	who, tok, accountID, _, err = codexUserSign(ctx, user)
	return who, tok, accountID, err
}

// codexUserSign is codexUserToken, with how to renew that sign-in.
func codexUserSign(ctx context.Context, user string) (who, tok, accountID string, renew codex.Renew, err error) {
	// the one signed in now, read from Codex's own file: the list of those
	// kept may not have caught up with it yet
	if live, ok := liveLogin("codex"); user == "" || ok && strings.EqualFold(live.User, user) {
		tok, accountID, err = codexToken(ctx, codexHome())
		renew = func(ctx context.Context, stale string) (string, string, error) {
			return codexTokenRenewing(ctx, codexHome(), stale)
		}
		return live.User, tok, accountID, renew, err
	}
	for _, l := range Logins("codex") {
		if strings.EqualFold(l.User, user) {
			who := l.User
			tok, accountID, err = savedLoginToken(ctx, "codex", who)
			renew = func(ctx context.Context, stale string) (string, string, error) {
				return renewSavedLoginFrom(ctx, "codex", who, stale)
			}
			return who, tok, accountID, renew, err
		}
	}
	return "", "", "", nil, fmt.Errorf("no ChatGPT account %q", user)
}

// codexUserWindows reads the windows and resets of the Codex account user
// (codexUserSign), renewing a sign-in the backend calls expired once.
func codexUserWindows(ctx context.Context, user string) (who string, windows []QuotaWindow, resets *codex.ResetCredits, err error) {
	who, tok, accountID, renew, err := codexUserSign(ViaLogin(ctx, "codex", user), user)
	if err != nil {
		return who, nil, nil, err
	}
	_, windows, resets, _, _, err = codexWindowsRenewing(ViaLogin(ctx, "codex", who), tok, accountID, renew)
	return who, windows, resets, err
}

// consumeCodexReset spends the reset credit; id makes a retry of the same
// request spend it once.
func consumeCodexReset(ctx context.Context, base, token, accountID, credit, id string) (codex.ResetOutcome, error) {
	var out codex.ResetOutcome
	body, _ := json.Marshal(map[string]string{"credit_id": credit, "redeem_request_id": id})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/wham/rate-limit-reset-credits/consume", bytes.NewReader(body))
	if err != nil {
		return out, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	for k, v := range codexAccountHeaders(accountID) {
		if v != "" {
			req.Header.Set(k, v)
		}
	}
	res, err := Keyed(http.DefaultClient).Do(req)
	if err != nil {
		return out, err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return out, fmt.Errorf("Codex reset: %s", http.StatusText(res.StatusCode))
	}
	var wire struct {
		Code         string `json:"code"`
		WindowsReset int    `json:"windows_reset"`
	}
	if err := json.Unmarshal(b, &wire); err != nil || wire.Code == "" {
		return out, errors.New("Codex reset: an answer that says nothing")
	}
	return codex.ResetOutcome{Code: wire.Code, Windows: wire.WindowsReset}, nil
}
