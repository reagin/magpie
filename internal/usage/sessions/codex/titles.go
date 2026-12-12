package codex

import (
	"os"
	"strings"
	"sync"
	"time"
)

// TitleApplication is an actual name write, not just a chat's current name.
// Keeping old writes lets an association survive a later manual rename.
type TitleApplication struct {
	Digest  string
	Updated time.Time
}

type TitleRecipient struct {
	ID      string
	Updated time.Time
}

var Titles struct {
	sync.Mutex
	Path         string
	Size, Offset int64
	Modified     time.Time
	File         os.FileInfo
	Names        map[string]string
	Last         map[string]TitleApplication
	Recipients   map[string][]TitleRecipient
	Writes       int
	Overflow     bool
}

const TitleApplicationLimit = 100000

func CollapseTitleSpaces(s string) string {
	n := len(s)
	if n == 0 {
		return ""
	}
	if s[0] > ' ' && s[n-1] > ' ' {
		clean := true
		prevSpace := false
		for i := range n {
			c := s[i]
			if c >= 0x80 || c < ' ' {
				clean = false
				break
			}
			if c == ' ' {
				if prevSpace {
					clean = false
					break
				}
				prevSpace = true
			} else {
				prevSpace = false
			}
		}
		if clean {
			return s
		}
	}
	return strings.Join(strings.Fields(s), " ")
}

func ParseFastRFC3339(b []byte) (time.Time, bool) {
	if len(b) < 20 || b[4] != '-' || b[7] != '-' || b[10] != 'T' || b[13] != ':' || b[16] != ':' || b[len(b)-1] != 'Z' {
		return time.Time{}, false
	}
	d2 := func(i int) (int, bool) {
		a, c := b[i]-'0', b[i+1]-'0'
		if a > 9 || c > 9 {
			return 0, false
		}
		return int(a)*10 + int(c), true
	}
	y1, ok1 := d2(0)
	y2, ok2 := d2(2)
	mon, ok3 := d2(5)
	day, ok4 := d2(8)
	hr, ok5 := d2(11)
	mn, ok6 := d2(14)
	sc, ok7 := d2(17)
	if !(ok1 && ok2 && ok3 && ok4 && ok5 && ok6 && ok7) {
		return time.Time{}, false
	}
	if mon < 1 || mon > 12 || day < 1 || day > 31 || hr > 23 || mn > 59 || sc > 59 {
		return time.Time{}, false
	}
	var nsec int
	if len(b) > 20 {
		if b[19] != '.' || len(b) == 21 || len(b) > 30 {
			return time.Time{}, false
		}
		scale := 100_000_000
		for i := 20; i < len(b)-1; i++ {
			c := b[i] - '0'
			if c > 9 {
				return time.Time{}, false
			}
			nsec += int(c) * scale
			scale /= 10
		}
	}
	year := y1*100 + y2
	t := time.Date(year, time.Month(mon), day, hr, mn, sc, nsec, time.UTC)
	if t.Year() != year || int(t.Month()) != mon || t.Day() != day {
		return time.Time{}, false
	}
	return t, true
}

func TitleDigest(name string) string {
	name = CollapseTitleSpaces(name)
	if name == "" {
		return ""
	}
	return codexFingerprint("title", name)
}
