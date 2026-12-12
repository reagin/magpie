package store

import (
	"time"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// PeakKey is the name day.Peaks keeps model's share in k's hours under.
func PeakKey(k catalog.Peak, model string) string { return string(k) + ":" + model }

// UseAt is use of tokens spent at at, with the share in each Peak's hours
// kept for a model billed by the hour.
func (s *State) UseAt(at time.Time, model string, t Tokens) {
	if t.Zero() {
		return
	}
	date := DateOf(at)
	s.Use(date, model, t)
	if !provider.HourBilled(model) {
		return
	}
	for _, k := range catalog.Peaks {
		if k.At(at) {
			d := s.Day(date)
			d.Peaks.At(PeakKey(k, model)).Add(t)
		}
	}
}

// UnuseAt takes back what useAt counted.
func (s *State) UnuseAt(at time.Time, model string, t Tokens) {
	date := DateOf(at)
	s.Unuse(date, model, t)
	if !provider.HourBilled(model) {
		return
	}
	d := s.Days.Of(date)
	if d == nil {
		return
	}
	for _, k := range catalog.Peaks {
		if !k.At(at) {
			continue
		}
		key := PeakKey(k, model)
		if i, ok := d.Peaks.find(key); ok {
			d.Peaks[i].V.Sub(t)
			if d.Peaks[i].V.Zero() {
				d.Peaks.Del(key)
			}
		}
	}
}
