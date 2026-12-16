package provider

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// readBalancePath picks the amount out of a reply by a dotted path, array
// items by their index: "data.total_available", "balance_infos.0.total_balance".
// It can be sums of paths and numbers, with + - * / and brackets, for a
// relay counting in its own units ("data.total_available / 500000") or
// telling what was used of a plan ("(1 - credits.monthlyCredits / 70) %").
// A "$" or "¥" before it is put in front of the amount; a "%" after it
// shows it as a percent of 1 (0.25 is 25%). A path alone that is not a
// number is shown as it is. A path through a list's items ("a.*.used",
// "a[status=active].used") is several values, which sum(), max(), min()
// or count() make one (balanceExpr). Several amounts, each with a label if
// wanted, go apart by ";" and are shown together: "5h: windowLimits.
// fiveHour.used / windowLimits.fiveHour.cap %; week: …; $credits.
// monthlyCredits" is "5h 0% · week 3.4% · $70.00"; one of them the reply
// hasn't is "—" while the others show. A part ending in "@" is a time
// (readBalanceTime): a Unix time in seconds or milliseconds, or a date in
// RFC 3339, shown as its date: "重置: quota.ResetsAt@".
func readBalancePath(b []byte, path string) (string, error) {
	parts, err := readBalanceParts(b, path)
	if err != nil {
		return "", err
	}
	return joinBalanceParts(parts), nil
}

// readBalanceParts is readBalancePath's amounts, each apart.
func readBalanceParts(b []byte, path string) ([]BalancePart, error) {
	if !strings.Contains(path, ";") && !strings.Contains(path, ":") {
		v, pct, err := readBalanceOne(b, path)
		if err != nil {
			return nil, err
		}
		return []BalancePart{{Text: v, Percent: pct}}, nil
	}
	var out []BalancePart
	var first error
	read := false
	for part := range strings.SplitSeq(path, ";") {
		if strings.TrimSpace(part) == "" {
			continue
		}
		label, expr, ok := strings.Cut(part, ":")
		if !ok {
			label, expr = "", part
		}
		label = strings.TrimSpace(label)
		v, pct, err := readBalanceOne(b, expr)
		if err != nil {
			// one amount the reply hasn't (an index past the list's end, a
			// window whose cap is 0) is "—", and the others still show
			// (#1993); the whole fails only when none can be read
			if label != "" {
				err = fmt.Errorf("%s: %w", label, err)
			}
			if first == nil {
				first = err
			}
			out = append(out, BalancePart{Label: label, Text: "—", Error: err.Error()})
			continue
		}
		read = true
		out = append(out, BalancePart{Label: label, Text: v, Percent: pct})
	}
	if len(out) == 0 {
		return nil, errors.New("no balance path: where in the reply the amount is, e.g. data.balance")
	}
	if !read {
		return nil, first
	}
	return out, nil
}

// readBalanceOne is one amount of a balance path, and its share in percent
// when it was asked as one; a path ending in "@" is a time, not an amount.
func readBalanceOne(b []byte, path string) (string, *float64, error) {
	path = strings.TrimSpace(path)
	if rest, ok := strings.CutSuffix(path, "@"); ok {
		// a time rather than a number: the same dotted path, read as one
		v, err := readBalanceTime(b, strings.TrimSpace(rest))
		return v, nil, err
	}
	sign := ""
	for _, s := range []string{"$", "¥", "€", "£"} {
		if rest, ok := strings.CutPrefix(path, s); ok {
			sign, path = s, strings.TrimSpace(rest)
			break
		}
	}
	percent := false
	if rest, ok := strings.CutSuffix(path, "%"); ok {
		percent, path = true, strings.TrimSpace(rest)
	}
	if path == "" {
		return "", nil, errors.New("no balance path: where in the reply the amount is, e.g. data.balance")
	}
	var reply any
	if err := json.Unmarshal(b, &reply); err != nil {
		return "", nil, errors.New("the reply is not JSON")
	}
	e := &balanceExpr{src: path, reply: reply}
	if e.lone() {
		// a path alone: its value, a number or not
		v, err := e.at(path)
		if err != nil {
			return "", nil, err
		}
		if n, ok := number(v); ok {
			return balanceAmount(sign, n, percent), balanceShare(n, percent), nil
		}
		if s, ok := v.(string); ok && s != "" && !percent {
			return sign + s, nil, nil
		}
		return "", nil, fmt.Errorf("%q in the reply is not an amount", path)
	}
	n, err := e.number()
	if err != nil {
		return "", nil, err
	}
	if math.IsInf(n, 0) || math.IsNaN(n) {
		return "", nil, fmt.Errorf("the balance path divides by nothing")
	}
	if sign == "" && e.dollar {
		sign = "$"
	}
	return balanceAmount(sign, n, percent), balanceShare(n, percent), nil
}

// readBalanceNumber is a balance field's amount as a number, with the
// sign before it ("$", "¥", "€", "£", "" for none) and whether it was
// asked as a share ("%" after it, the number then 0.25 for 25%).
func readBalanceNumber(b []byte, path string) (n float64, sign string, percent bool, err error) {
	path = strings.TrimSpace(path)
	for _, s := range []string{"$", "¥", "€", "£"} {
		if rest, ok := strings.CutPrefix(path, s); ok {
			sign, path = s, strings.TrimSpace(rest)
			break
		}
	}
	if rest, ok := strings.CutSuffix(path, "%"); ok {
		percent, path = true, strings.TrimSpace(rest)
	}
	if path == "" {
		return 0, sign, percent, errors.New("no path: where in the reply the amount is, e.g. data.used")
	}
	var reply any
	if err := json.Unmarshal(b, &reply); err != nil {
		return 0, sign, percent, errors.New("the reply is not JSON")
	}
	e := &balanceExpr{src: path, reply: reply}
	if e.lone() {
		v, err := e.at(path)
		if err != nil {
			return 0, sign, percent, err
		}
		n, ok := number(v)
		if !ok {
			return 0, sign, percent, fmt.Errorf("%q in the reply is not an amount", path)
		}
		return n, sign, percent, nil
	}
	if n, err = e.number(); err != nil {
		return 0, sign, percent, err
	}
	if math.IsInf(n, 0) || math.IsNaN(n) {
		return 0, sign, percent, fmt.Errorf("%q divides by nothing", path)
	}
	if sign == "" && e.dollar {
		sign = "$"
	}
	return n, sign, percent, nil
}

// readBalanceTime is what a balance field's part ending in "@" shows of the
// reply, at the dotted path it names: a time. It is a Unix time in seconds
// (or in milliseconds, when it is past 1e11), a number or a string of one,
// or a date in RFC 3339 or in a date alone; it shows as its date in
// figures (2026-12-10), or as its time of day (09:30) on the day it falls
// on, on this computer's clock.
// A field time still ahead is worth naming as a reset; anything the reply
// hasn't, or can't be read as a time, fails as an amount does.
func readBalanceTime(b []byte, path string) (string, error) {
	if path == "" {
		return "", errors.New(`a time needs a path before its "@", e.g. quota.resetsAt@`)
	}
	t, err := readBalanceClock(b, path)
	if err != nil {
		return "", err
	}
	// figures only, so a card in any language reads it: no month names
	if y, m, d := time.Now().Date(); t.Year() == y && t.Month() == m && t.Day() == d {
		return t.Format("15:04"), nil
	}
	return t.Format("2006-01-02"), nil
}

// readBalanceClock is the time at path in the reply b (balanceClock).
func readBalanceClock(b []byte, path string) (time.Time, error) {
	path = strings.TrimSpace(path)
	var reply any
	if err := json.Unmarshal(b, &reply); err != nil {
		return time.Time{}, errors.New("the reply is not JSON")
	}
	e := &balanceExpr{src: path, reply: reply}
	v, err := e.at(path)
	if err != nil {
		return time.Time{}, err
	}
	t, err := balanceClock(v)
	if err != nil {
		return time.Time{}, fmt.Errorf("%q in the reply is not a time: %w", path, err)
	}
	return t, nil
}

// balanceClock reads v as a time: a Unix time in seconds, or milliseconds
// past 1e11, a number or a string of one; or RFC 3339 text, or a date alone
// (2026-12-10), which is midnight local.
func balanceClock(v any) (time.Time, error) {
	if s, ok := v.(string); ok {
		s = strings.TrimSpace(s)
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return unixClock(f)
		}
		for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
			if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
				return t.In(time.Local), nil
			}
		}
		return time.Time{}, fmt.Errorf("%q is not a date", s)
	}
	if n, ok := number(v); ok {
		return unixClock(n)
	}
	return time.Time{}, errors.New("not a date or a number")
}

// unixClock is a Unix time in seconds, or in milliseconds when it is past
// 1e11 (year 5138 in seconds), as this computer's clock. A number too small
// to be a time (a count of 5, the epoch itself) is refused rather than
// shown as 1970: a field naming a time names one ahead.
func unixClock(f float64) (time.Time, error) {
	if f != f || math.IsInf(f, 0) || f < 1e9 || f >= 1<<63 {
		return time.Time{}, errors.New("not a time")
	}
	// 1e11 seconds is year 5138; past it the figure is milliseconds
	if f >= 1e11 {
		return time.UnixMilli(int64(f)).In(time.Local), nil
	}
	return time.Unix(int64(f), 0).In(time.Local), nil
}

// balanceShare is an amount asked as a percent, 0.25 as 25; nil for one
// that wasn't.
func balanceShare(n float64, percent bool) *float64 {
	if !percent {
		return nil
	}
	p := n * 100
	return &p
}

func balanceAmount(sign string, n float64, percent bool) string {
	if percent {
		return sign + strings.TrimSuffix(strconv.FormatFloat(n*100, 'f', 1, 64), ".0") + "%"
	}
	return money(sign, n)
}
