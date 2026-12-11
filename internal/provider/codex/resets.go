package codex

import (
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"strings"
	"time"
)

// ResetCredits is how many rate-limit resets an account holds and the
// soonest one of them runs out; Until is nil when none does, or when that
// couldn't be read (untilUnread then).
type ResetCredits struct {
	Count int        `json:"count"`
	Until *time.Time `json:"until,omitempty"`
	// ByWindow: each reset is for one window, FiveHour of the five hours'
	// and Weekly of the week's, and is spent on the vendor's own page (a
	// GLM Coding team plan's, zcode_team.go), not from magpie
	ByWindow bool `json:"byWindow,omitempty"`
	FiveHour int  `json:"fiveHour,omitempty"`
	Weekly   int  `json:"weekly,omitempty"`
	// Team: the resets are a GLM Coding team plan's, not the person's own
	Team bool `json:"team,omitempty"`
	// Each is every reset still to be used and when it runs out, the
	// soonest first, one that never does last (#960: the card's tooltip
	// lists them, where it only said the first). Empty when the vendor
	// didn't say.
	Each []ResetCard `json:"each,omitempty"`
	// WeekEnds is when the account's week, used up at the reading,
	// renews (weekUsedUp): the GUI says a reset used by itself waits for
	// it when that is within the hours set (settings' ResetWait). Nil
	// while the week isn't used up.
	WeekEnds *time.Time `json:"weekEnds,omitempty"`
	// untilUnread: when they run out couldn't be read, so a nil Until is
	// not known, not "never" — the reset about to run out is looked at
	// again soon rather than left for hours (SpendExpiringCodexResets)
	UntilUnread bool `json:"-"`
}

// ResetCard is one reset: when it runs out (nil: it never does) and, of
// resets counted by window, which one's ("fiveHour", "weekly"). ID is a
// Codex reset's own credit id, which a use by hand names to spend that
// one rather than the one that runs out first (UseCodexResetCard).
type ResetCard struct {
	Until  *time.Time `json:"until,omitempty"`
	Window string     `json:"window,omitempty"`
	ID     string     `json:"id,omitempty"`
}

// SortResetCards puts the resets in the order they run out, one that
// never does after all that do.
func SortResetCards(cs []ResetCard) {
	slices.SortStableFunc(cs, func(a, b ResetCard) int {
		switch {
		case a.Until == nil && b.Until == nil:
			return 0
		case a.Until == nil:
			return 1
		case b.Until == nil:
			return -1
		}
		return a.Until.Compare(*b.Until)
	})
}

// Words are the resets counted: "2 resets", or by window, "2 five-hour
// resets · 1 weekly reset".
func (r ResetCredits) Words() string {
	n := func(c int, unit string) string {
		if c == 1 {
			return "1 " + unit
		}
		return fmt.Sprintf("%d %ss", c, unit)
	}
	if !r.ByWindow {
		return n(r.Count, "reset")
	}
	var out []string
	if r.FiveHour > 0 {
		out = append(out, n(r.FiveHour, "five-hour reset"))
	}
	if r.Weekly > 0 {
		out = append(out, n(r.Weekly, "weekly reset"))
	}
	return strings.Join(out, " · ")
}

// ResetDetailsTimeout bounds the second look, at when the resets run
// out: without it the count alone is shown. The background look at a
// reset about to run out waits longer (WithResetDetailsWait): nobody
// waits on it, and without it the reset can't be spent in time.
var ResetDetailsTimeout = 4 * time.Second

type ResetDetailsWaitKey struct{}

// WithResetDetailsWait has the reads made with ctx wait up to d for when
// the resets run out, in place of ResetDetailsTimeout.
func WithResetDetailsWait(ctx context.Context, d time.Duration) context.Context {
	return context.WithValue(ctx, ResetDetailsWaitKey{}, d)
}

type ResetCreditsWire struct {
	AvailableCount int                           `json:"available_count"`
	Credits        []codexResetCreditsWireCredit `json:"credits"`
}

type codexResetCreditsWireCredit struct {
	ID        string  `json:"id"`
	ResetType string  `json:"reset_type"`
	Status    string  `json:"status"`
	GrantedAt string  `json:"granted_at"`
	ExpiresAt *string `json:"expires_at"`
}

// First is the credit still to be used that runs out first, and when:
// one that never runs out comes after all that do. id is "" when none is
// left.
func (w ResetCreditsWire) First() (id string, at *time.Time) {
	return w.FirstWhere(func(*time.Time) bool { return true })
}

// FirstWhere is first of the credits whose expiry (nil: never) ok takes.
func (w ResetCreditsWire) FirstWhere(ok func(*time.Time) bool) (id string, at *time.Time) {
	for _, c := range w.Credits {
		if c.Status != "available" || c.ID == "" {
			continue
		}
		t := c.expires()
		if !ok(t) {
			continue
		}
		if id == "" || t != nil && (at == nil || t.Before(*at)) {
			id, at = c.ID, t
		}
	}
	return id, at
}

// expires is when the credit runs out, nil when it never does (or that
// can't be read, as its card says too).
func (c codexResetCreditsWireCredit) expires() *time.Time {
	if c.ExpiresAt == nil {
		return nil
	}
	p, err := time.Parse(time.RFC3339, *c.ExpiresAt)
	if err != nil {
		return nil
	}
	return &p
}

// ExpiresOf is when credit runs out (nil: never).
func (w ResetCreditsWire) ExpiresOf(credit string) *time.Time {
	for _, c := range w.Credits {
		if c.ID == credit {
			return c.expires()
		}
	}
	return nil
}

// Held says whether credit is one of those still to be used.
func (w ResetCreditsWire) Held(credit string) bool {
	return slices.ContainsFunc(w.Credits, func(c codexResetCreditsWireCredit) bool {
		return c.ID == credit && c.Status == "available"
	})
}

// Soonest is when the first of the credits still to be used runs out, nil
// when none of them does.
func (w ResetCreditsWire) Soonest() *time.Time {
	_, at := w.First()
	return at
}

// Each is every credit still to be used, as ResetCredits.Each lists them.
func (w ResetCreditsWire) Each() []ResetCard {
	var out []ResetCard
	for _, c := range w.Credits {
		if c.Status != "available" || c.ID == "" {
			continue
		}
		out = append(out, ResetCard{ID: c.ID, Until: c.expires()})
	}
	SortResetCards(out)
	return out
}

// ResetNoneInDays is magpie's own outcome, never the vendor's: no reset
// held has the days left the user lets one used by itself have
// (settings' ResetDays), so none was spent.
const ResetNoneInDays = "none_in_days"

// ResetWeekRenews is magpie's own outcome too: the used-up week renews
// within the hours set to wait for it (settings' ResetWait), and the reset
// that would be spent is still there after, so none was (WaitsForWeek).
const ResetWeekRenews = "week_renews"

// ResetOutcome is what spending a reset did: Code is the vendor's word for
// it (reset, nothing_to_reset, no_credit, already_redeemed) and Windows
// how many windows started again. Claude's resets are gone (9bf6d4352,
// #1972); "already_used" below was their word and no longer comes.
type ResetOutcome struct {
	Code    string `json:"code"`
	Windows int    `json:"windows"`
}

// Text says an outcome in words.
func (o ResetOutcome) Text() string {
	switch o.Code {
	case "reset":
		if o.Windows == 1 {
			return "1 window started again"
		}
		return fmt.Sprintf("%d windows started again", o.Windows)
	case "nothing_to_reset":
		return "nothing to reset — no window has been used, and the reset is kept"
	case "no_credit":
		return "no reset left on the account"
	case "already_redeemed", "already_used":
		return "that reset was already used"
	case ResetNoneInDays:
		return "no reset has the days left set for one used by itself, so none was used"
	case ResetWeekRenews:
		return "the week renews within the hours set to wait for it, and the reset is still there after, so none was used"
	}
	return o.Code
}

// NewRedeemID is a random UUID (v4), the consume call's idempotency key.
func NewRedeemID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
