package websearch

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/internal/provider"
)

// A search API given several keys (#1477) spreads its searches over them
// (SlouchyQuill on Discord, after dsh-tavily-pool): each search starts
// from the next key, or from the first when the API is set to use them in
// order (provider.SearchPickOrder). A key the API refused lately, or one a
// quota read found used up, rests: it is asked only after every key that
// isn't resting, the one whose rest ends first before the others, so a
// search still has every key to fall back on.

// Rest is why a key rests, and until when.
type Rest struct {
	Until time.Time
	Why   string // "turned away", "out of credit", "rate limited", "used up"
}

var (
	// Rests is, by KeyID, the Rest of each key resting
	Rests sync.Map
	// Turns is, by vendor, how many searches have taken a turn: the
	// key the next one starts from
	Turns sync.Map
)

// KeyID is how a key is known here: its vendor and a hash, so no
// map, log or dump holds the key itself.
func KeyID(vendor, key string) string {
	sum := sha256.Sum256([]byte(key))
	return vendor + " " + hex.EncodeToString(sum[:8])
}

// The rests a refusal earns. A rate limit says when to come back
// (Retry-After), held between its bounds; a key turned away (401/403) may
// be fixed by the user, so it is tried again in a few minutes; one out of
// credit gets its credit back no sooner than a top-up, so it rests longer.
const (
	RateLimitRest    = time.Minute
	RateLimitRestMin = 30 * time.Second
	RateLimitRestMax = 10 * time.Minute
	TurnedAwayRest   = 10 * time.Minute
	OutOfCreditRest  = time.Hour
)

// RestFor is how long a key a search API refused with this status rests,
// and why. 432 and 433 are Tavily's own (its plan's and its pay-as-you-go
// limit), out of credit there; from any other API they are only a refusal,
// and rest as a rate limit does.
func RestFor(vendor string, status int, retryAfter string, now time.Time) (time.Duration, string) {
	switch {
	case status == 401 || status == 403:
		return TurnedAwayRest, "turned away"
	case status == 402, vendor == "tavily" && (status == 432 || status == 433):
		return OutOfCreditRest, "out of credit"
	}
	d := RateLimitRest
	if s, err := strconv.Atoi(retryAfter); err == nil && s >= 0 {
		d = time.Duration(s) * time.Second
	} else if at, err := http.ParseTime(retryAfter); err == nil {
		d = at.Sub(now)
	}
	return min(max(d, RateLimitRestMin), RateLimitRestMax), "rate limited"
}

// RestKey sets a key resting for d; a rest it has that ends later
// is kept. Until is on the wall clock (Round(0) drops the monotonic
// reading, which stops while macOS sleeps), so a rest set before a
// night's sleep ends when the clock says.
func RestKey(vendor, key string, d time.Duration, why string, now time.Time) {
	r := Rest{Until: now.Add(d).Round(0), Why: why}
	if was, ok := RestOf(vendor, key, now); ok && was.Until.After(r.Until) {
		return
	}
	Rests.Store(KeyID(vendor, key), r)
}

// WakeKey ends a key's rest: it answered, or a quota read found it
// has credit.
func WakeKey(vendor, key string) { Rests.Delete(KeyID(vendor, key)) }

// RestOf is the rest a key is in now, if it is.
func RestOf(vendor, key string, now time.Time) (Rest, bool) {
	v, ok := Rests.Load(KeyID(vendor, key))
	if !ok {
		return Rest{}, false
	}
	r := v.(Rest)
	if !now.Before(r.Until) {
		return Rest{}, false
	}
	return r, true
}

// KeyRest is why a search API's key rests now (KeyOrder asks
// it last), and until when; "" when it doesn't.
func KeyRest(vendor, key string) (string, time.Time) {
	if r, ok := RestOf(vendor, key, time.Now()); ok {
		return r.Why, r.Until
	}
	return "", time.Time{}
}

// KeyOrder is the order a search asks a's keys in, by their index:
// from the key whose turn it is (the first, for SearchPickOrder), each
// key resting put after those that aren't, the soonest awake first.
// Taking turns, each call moves the next search on by one.
func KeyOrder(a provider.SearchAPI, keys []string, now time.Time) []int {
	n := len(keys)
	start := 0
	if a.Pick != provider.SearchPickOrder && n > 1 {
		v, _ := Turns.LoadOrStore(a.Vendor, new(atomic.Uint64))
		start = int((v.(*atomic.Uint64).Add(1) - 1) % uint64(n))
	}
	order := make([]int, 0, n)
	var resting []int
	until := map[int]time.Time{}
	for k := range n {
		i := (start + k) % n
		if r, ok := RestOf(a.Vendor, keys[i], now); ok {
			resting, until[i] = append(resting, i), r.Until
			continue
		}
		order = append(order, i)
	}
	slices.SortStableFunc(resting, func(x, y int) int { return until[x].Compare(until[y]) })
	return append(order, resting...)
}

// ForgetKeys forgets every rest and turn: a test's fresh start.
func ForgetKeys() {
	Rests.Clear()
	Turns.Clear()
}

// KeyLabel is how an error names one of several keys: its place in the
// list and the key masked.
func KeyLabel(i int, key string) string {
	return "key " + strconv.Itoa(i+1) + " (" + cmp.Or(provider.MaskSearchKey(key), "none") + ")"
}
