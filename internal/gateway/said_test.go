package gateway

import (
	"strings"

	"github.com/yetone/magpie/internal/gateway/ir"
)

// said writes events as tagged runs, |text:…|call:id/name…, for a test to
// compare.
func said(evs []ir.Event) string {
	var b strings.Builder
	last := ir.EventKind(-1)
	for _, ev := range evs {
		tag := map[ir.EventKind]string{ir.KText: "text", ir.KThink: "think", ir.KToolStart: "call", ir.KToolArgs: "args", ir.KStop: "stop", ir.KError: "error"}[ev.Kind]
		if tag == "" {
			continue
		}
		if ev.Kind != last || ev.Kind == ir.KToolStart {
			b.WriteString("|" + tag + ":")
		}
		last = ev.Kind
		switch ev.Kind {
		case ir.KToolStart:
			b.WriteString(ev.ID + "/" + ev.Name)
		case ir.KStop:
			b.WriteString(ev.Stop)
		default:
			b.WriteString(ev.Text)
		}
	}
	return b.String()
}
