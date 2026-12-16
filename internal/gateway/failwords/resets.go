package failwords

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
)

// resetsIn is how long until a used-up ChatGPT account is back, as its
// refusal says: {"error":{"type":"usage_limit_reached","resets_at":<unix>,
// "resets_in_seconds":<n>}}. A stream's error frame is kept as its error
// object alone (holdWriter.errBody), so the same members on the body
// itself count too: doubao-work ends a stream begun with reasoning with
// {"error":{"status":429,"resets_at":<the 1st of next month>}}, and read
// only under "error" that rest was the 15 minutes guessed for no word of
// a reset (aaron0x10 on X). Zero when it doesn't say.
func resetsIn(body []byte, now time.Time) time.Duration {
	type said struct {
		At int64 `json:"resets_at"`
		In int64 `json:"resets_in_seconds"`
	}
	var e struct {
		Error said `json:"error"`
		said
	}
	if json.Unmarshal(body, &e) != nil {
		return 0
	}
	for _, s := range []said{e.Error, e.said} {
		if t := time.Unix(s.At, 0); s.At > 0 && t.After(now) {
			return t.Sub(now)
		}
		if s.In > 0 {
			return time.Duration(s.In) * time.Second
		}
	}
	return 0
}

// ResetsAt is how long until a used-up subscription is back, as its
// refusal says: Claude Code's "usage limit reached|<unix>", ChatGPT's
// resets_at / resets_in_seconds, or a time written beside the word for
// coming back (ResetsWritten). Zero when it doesn't say.
func ResetsAt(body []byte, now time.Time) time.Duration {
	if m := resetsWords.FindSubmatch(body); m != nil {
		if n, _ := strconv.ParseInt(string(m[1]), 10, 64); time.Unix(n, 0).After(now) {
			return time.Unix(n, 0).Sub(now)
		}
	}
	if d := resetsIn(body, now); d > 0 {
		return d
	}
	if d := ResetsWritten(body, now); d > 0 {
		return d
	}
	if d := ResetsZhipu(body, now); d > 0 {
		return d
	}
	return ResetsAfter(body)
}

// ZhipuResets: Zhipu's 1308 and 1310 (Z.ai and bigmodel.cn, GLM Coding
// Plan), as its error code pages give them: "Usage limit reached for 5
// hour. Your limit will reset at 2026-09-22 01:18:11", "Weekly/Monthly
// Limit Exhausted. Your limit will reset at …", "已达到 5 小时的使用上限。
// 您的限额将在 … 重置". The time has no zone; it is Beijing's (a 1308
// received at 2026-09-21T17:17:32Z said 01:18:11, 39 seconds later read as
// UTC+8, 8 hours later as UTC). Read with ResetsWhen's offset alone, it was
// not read at all, and the key rested a quarter of an hour, not until the
// time Z.ai named (Player on Discord: "reset at 2026-10-15 20:12", "not
// asked again before 17:12"). Only these words, then a whole date and a
// time to the minute at least, with no digit, colon or zone after it.
var ZhipuResets = lazyre.New(`(?:\bYour limit will reset at|您的限额将在)\s*(\d{4})-(\d{2})-(\d{2})[ T](\d{2}):(\d{2})(?::(\d{2}))?(\s*\S{0,3})`)

// HeldClock is when a key or model held out of its allowance is asked
// again, as an error put in words says it. The agent reading it, or a
// Remote magpie's user, may be on another clock than this magpie's, so the
// offset goes with it: "20:12 UTC+8" today, else "Oct 16 09:00 UTC+8".
// Without it a magpie on UTC+8 said "not asked again before 17:12" to a
// user who couldn't tell whose 17:12 it was (Player on Discord).
func HeldClock(t, now time.Time) string { return HeldClockIn(t, now, time.Local) }

// HeldClockIn is HeldClock on the clock of loc.
func HeldClockIn(t, now time.Time, loc *time.Location) string {
	t, now = t.In(loc), now.In(loc)
	s := t.Format("Jan 2 15:04")
	if y, m, d := t.Date(); now.Year() == y && now.Month() == m && now.Day() == d {
		s = t.Format("15:04")
	}
	_, off := t.Zone()
	sign := "+"
	if off < 0 {
		sign, off = "-", -off
	}
	z := fmt.Sprintf("UTC%s%d", sign, off/3600)
	if m := off % 3600 / 60; m > 0 {
		z += fmt.Sprintf(":%02d", m)
	}
	return s + " " + z
}

// ZhipuZone is the zone Zhipu writes its reset times in.
var ZhipuZone = time.FixedZone("UTC+8", 8*3600)

// ResetsZhipu is how long until the time a Zhipu 1308 or 1310 names
// (ZhipuResets), read in Beijing's time. Zero when there is none, it isn't
// a real date, it is written with a zone of its own (ResetsWritten reads
// those), it has passed, or it is further off than longestSaid.
func ResetsZhipu(body []byte, now time.Time) time.Duration {
	m := ZhipuResets.FindSubmatch(Of(body))
	if m == nil {
		return 0
	}
	// cut in its seconds ("20:12:1"), or a zone after it: not this form
	if after := bytes.TrimLeft(m[7], " "); len(after) > 0 && (after[0] >= '0' && after[0] <= '9' || after[0] == ':' || after[0] == '+' || after[0] == '-' || bytes.HasPrefix(bytes.ToUpper(after), []byte("UTC")) || bytes.HasPrefix(bytes.ToUpper(after), []byte("GMT")) || after[0] == 'Z') {
		return 0
	}
	n := make([]int, 6)
	for i, g := range m[1:7] {
		if len(g) > 0 {
			n[i], _ = strconv.Atoi(string(g))
		}
	}
	y, mo, d, h, mi, sec := n[0], n[1], n[2], n[3], n[4], n[5]
	t := time.Date(y, time.Month(mo), d, h, mi, sec, 0, ZhipuZone)
	if t.Year() != y || int(t.Month()) != mo || t.Day() != d || t.Hour() != h || t.Minute() != mi || t.Second() != sec {
		return 0
	}
	if w := t.Sub(now); w > 0 && w <= longestSaid(body) {
		return w
	}
	return 0
}

// resetsInWords: a refusal that says how long until it is back in days,
// hours and minutes, as Factory's 402 does: "You've reached your weekly
// standard usage limit (resets in 0h 19min)" (#1979). At least one of
// them, each a number and its unit, and nothing else between.
var resetsInWords = lazyre.New(`(?i)\bresets? in (?:(\d+)\s*d(?:ays?)?\b\s*)?(?:(\d+)\s*h(?:ours?|rs?)?\b\s*)?(?:(\d+)\s*m(?:in(?:utes?|s)?)?\b)?`)

// quotaResetAfter: Antigravity's (Google Code Assist's) 429 for a model's
// allowance used up, which writes how long until it is back as Go prints
// a duration: "You have exhausted your capacity on this model. Your quota
// will reset after 3h19m30s." Unread, the account rested the quarter of
// an hour of a quota that says nothing, and the account first in order
// was asked again, and refused, every 15 minutes for the hours or days
// its quota was out (Dani Ariyanto on Discord, 10-24). agy's own notice
// for an account's quota used up says it the same way: "Individual quota
// reached. Please upgrade your subscription to increase your limits.
// Resets in 1h18m40s." (@Airan_FS on X, through the agy-cli plugin), which
// resetsInWords can't read, as no word ends after its "h". Its notice
// for the account's third-party (Claude and GPT-OSS) quota used up says it
// so too: "Third-party quota reached. Please switch to Gemini models or
// upgrade your subscription to increase your limits. Resets in 3h22m19s."
// (@Airan_FS on X, 11-23).
var quotaResetAfter = lazyre.New(`(?i)\b(?:quota will reset after|(?:individual|third-party) quota reached\b[^\n]{0,160}?\bresets in) ((?:\d+h)?(?:\d+m)?(?:\d+(?:\.\d+)?s)?)`)

// ResetsAfter is how long the refusal says until it is back
// (resetsInWords, quotaResetAfter, soonWords), held to longestWritten. Zero when it
// doesn't say.
func ResetsAfter(body []byte) time.Duration {
	body = Of(body)
	if d := SpanWritten(resetsInWords.FindSubmatch(body)); d > 0 {
		return d
	}
	if m := quotaResetAfter.FindSubmatch(body); m != nil && len(m[1]) > 0 {
		if d, err := time.ParseDuration(string(m[1])); err == nil && d > 0 && d <= longestWritten {
			return d
		}
	}
	return soonWritten(body)
}

// soonWords: a refusal that says in seconds, or in Chinese minutes, how
// long until it is back: "try again in 30 seconds", "retry after 20s",
// "resets in 45 secs", "请 1 分钟后重试", "30秒后再试". The English minutes,
// hours and days are resetsInWords' and TryAgainIn's.
var soonWords = lazyre.New(`(?i)\b(?:resets? (?:in|after)|try again in|retry (?:in|after))\s*(\d+(?:\.\d+)?)\s*(?:s|secs?|seconds?)\b|(\d+)\s*(秒|分钟)钟?\s*(?:之?后)`)

// soonest is the longest a refusal may say it is back in for a 429 to be
// a rate limit waited out, not a plan used up: as long as a provider's
// patience can be set to wait (provider.PatienceLongest).
const soonest = time.Duration(provider.PatienceLongest) * time.Second

// soonWritten is the seconds, or Chinese minutes, a refusal says until it
// is back (soonWords). Zero when it doesn't say.
func soonWritten(body []byte) time.Duration {
	m := soonWords.FindSubmatch(body)
	switch {
	case m == nil:
		return 0
	case len(m[1]) > 0:
		n, _ := strconv.ParseFloat(string(m[1]), 64)
		return time.Duration(n * float64(time.Second))
	}
	n, _ := strconv.Atoi(string(m[2]))
	if string(m[3]) == "分钟" {
		return time.Duration(n) * time.Minute
	}
	return time.Duration(n) * time.Second
}

// backIn is how long a refusal says in words until it is back: ResetsAfter,
// or a "try again in" (TryAgainIn). Zero when it doesn't say.
func backIn(body []byte) time.Duration {
	body = Of(body)
	if d := ResetsAfter(body); d > 0 {
		return d
	}
	return SpanWritten(TryAgainIn.FindSubmatch(body))
}

// BackSoon says a refusal says it is back within soonest.
func BackSoon(body []byte) bool {
	d := backIn(body)
	return d > 0 && d <= soonest
}

// SpanWritten is the days, hours and minutes a match of resetsInWords or
// TryAgainIn names, held to longestWritten. Zero when it names none.
func SpanWritten(m [][]byte) time.Duration {
	if m == nil || len(m[1])+len(m[2])+len(m[3]) == 0 {
		return 0
	}
	var d time.Duration
	for i, unit := range []time.Duration{24 * time.Hour, time.Hour, time.Minute} {
		if n, err := strconv.Atoi(string(m[i+1])); err == nil {
			d += time.Duration(n) * unit
		}
	}
	if d > longestWritten {
		return 0
	}
	return d
}

// longestWritten is the furthest off a reset time written in words is
// believed: WorkBuddy's frequency limits come back within the day, and a
// time further off than a week is more likely a misreading than a reset.
const longestWritten = 7 * 24 * time.Hour

// LongestMonthly is the furthest off a written reset of a month's
// allowance is believed, and the longest an account or key out of one
// sits out: a month, and days over. Ark's monthly quota used up on the
// 22nd resets on the 31st, 9 days off; held to the week, it was read as
// no reset and asked again every quotaRest till the month turned (#3276).
const LongestMonthly = 35 * 24 * time.Hour

// longestSaid is the furthest off a reset time a refusal writes is
// believed: LongestMonthly when it says its allowance is a month's
// (Monthly), else longestWritten.
func longestSaid(body []byte) time.Duration {
	if Monthly.Match(Of(body)) {
		return LongestMonthly
	}
	return longestWritten
}

// ResetsWritten is how long until the time a refusal names in words
// (ResetsWhen), read in the offset it is written with. Zero when there is
// none, it isn't a real date, it has passed, or it is further off than
// longestSaid.
func ResetsWritten(body []byte, now time.Time) time.Duration {
	m := ResetsWhen.FindSubmatch(Of(body))
	if m == nil {
		return resetsOnDate(body, now)
	}
	// the offset after UTC or GMT, else as Go prints it (Ark's +0800 CST)
	sign, oh, om := m[7], m[8], m[9]
	if len(sign) == 0 {
		sign, oh, om = m[10], m[11], m[12]
	}
	n := make([]int, 8)
	for i, g := range [][]byte{m[1], m[2], m[3], m[4], m[5], m[6], oh, om} {
		if len(g) > 0 {
			n[i], _ = strconv.Atoi(string(g))
		}
	}
	y, mo, d, h, mi, sec, offH, offM := n[0], n[1], n[2], n[3], n[4], n[5], n[6], n[7]
	if offH > 14 || offM > 59 {
		return 0
	}
	off := offH*3600 + offM*60
	if string(sign) == "-" {
		off = -off
	}
	t := time.Date(y, time.Month(mo), d, h, mi, sec, 0, time.FixedZone("", off))
	// a date time.Date had to carry over (2026-13-45, 24:61) isn't one
	if t.Year() != y || int(t.Month()) != mo || t.Day() != d || t.Hour() != h || t.Minute() != mi || t.Second() != sec {
		return 0
	}
	if w := t.Sub(now); w > 0 && w <= longestSaid(body) {
		return w
	}
	return 0
}

// resetsOnDate is how long until the date and time a refusal writes
// (ResetsDated), in UTC and the offset after it, if any. Zero when there is
// none, its month isn't one, it isn't a real date, it has passed, or it is
// further off than longestSaid: the rest is then what it would have been
// without it, never "forever".
func resetsOnDate(body []byte, now time.Time) time.Duration {
	m := ResetsDated.FindSubmatch(Of(body))
	if m == nil {
		return 0
	}
	num := func(g []byte) int {
		n, _ := strconv.Atoi(string(g))
		return n
	}
	var y, mo, d int
	switch {
	case len(m[3]) > 0: // 8 Dec 2026
		y, mo, d = num(m[3]), monthNamed(m[2]), num(m[1])
	case len(m[6]) > 0: // Dec 8, 2026
		y, mo, d = num(m[6]), monthNamed(m[4]), num(m[5])
	default: // 2026-12-08
		y, mo, d = num(m[7]), num(m[8]), num(m[9])
	}
	h, mi, sec := num(m[10]), num(m[11]), num(m[12])
	offH, offM := num(m[14]), num(m[15])
	if mo == 0 || offH > 14 || offM > 59 {
		return 0
	}
	off := offH*3600 + offM*60
	if string(m[13]) == "-" {
		off = -off
	}
	t := time.Date(y, time.Month(mo), d, h, mi, sec, 0, time.FixedZone("", off))
	// a date time.Date had to carry over (31 Feb, 24:61) isn't one
	if t.Year() != y || int(t.Month()) != mo || t.Day() != d || t.Hour() != h || t.Minute() != mi || t.Second() != sec {
		return 0
	}
	if w := t.Sub(now); w > 0 && w <= longestSaid(body) {
		return w
	}
	return 0
}

// monthNamed is the month an English name or its abbreviation of three
// letters or more names ("Dec", "Sept", "December"), else 0.
func monthNamed(w []byte) int {
	name := strings.ToLower(strings.TrimSuffix(string(w), "."))
	if len(name) < 3 {
		return 0
	}
	if name == "sept" {
		return 9
	}
	for mo := time.January; mo <= time.December; mo++ {
		if strings.HasPrefix(strings.ToLower(mo.String()), name) {
			return int(mo)
		}
	}
	return 0
}
