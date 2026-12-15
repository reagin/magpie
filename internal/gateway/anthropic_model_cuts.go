package gateway

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
)

type modelCuts struct{ billing, display bool }

func passthroughCuts(p provider.Provider, proto provider.Protocol, model, upstream string) modelCuts {
	if proto != provider.Anthropic {
		return modelCuts{}
	}
	return modelCuts{billing: dropsBillingLine(p, proto, model, upstream), display: foreignDisplay(upstream)}
}

// modelWithCuts replaces the model and eligible Anthropic values in one
// copy of a validated long body, updating its held spans as it goes. A nil
// facts result lets the regular model and later protocol rewrites handle it.
func modelWithCuts(body []byte, members []fastjson.Span, model string, cuts modelCuts) ([]byte, *fastjson.LongFacts, bool) {
	lead := fastjson.SkipSpace(body, 0)
	raw := body[lead:]
	modelAt, systemAt, thinkingAt := -1, -1, -1
	models, systems, thoughts := 0, 0, 0
	for i, m := range members {
		key, _ := fastjson.FactStringView(raw[m.K0:m.K1])
		switch {
		case strings.EqualFold(key, "model"):
			models++
			if key == "model" && modelAt < 0 {
				modelAt = i
			}
		case cuts.billing && strings.EqualFold(key, "system"):
			systems++
			if key == "system" {
				systemAt = i
			}
		case cuts.display && strings.EqualFold(key, "thinking"):
			thoughts++
			if key == "thinking" {
				thinkingAt = i
			}
		}
	}
	if modelAt < 0 {
		return nil, nil, false
	}
	value := func(i int) []byte {
		m := members[i]
		return raw[m.V0:m.V1:m.V1]
	}
	old, quoted := fastjson.FactStringView(value(modelAt))
	if !quoted || old == model {
		return nil, nil, false
	}

	type edit struct {
		index int
		value []byte
	}
	var buf [3]edit
	edits := buf[:0]
	billed := false
	if systemAt >= 0 && systems == 1 {
		if system := value(systemAt); bytes.Contains(system, []byte(billingHeader)) {
			if cut, changed := systemWithoutBilling(gjson.Parse(fastjson.BytesStr(system))); changed && cut != nil {
				edits = append(edits, edit{systemAt, cut})
				billed = true
			}
		}
	}
	// Later readers may choose different occurrences of a duplicate key.
	if thinkingAt >= 0 && thoughts == 1 && models == 1 {
		if thinking := value(thinkingAt); bytes.Contains(thinking, []byte(`"display"`)) && gjson.Get(fastjson.BytesStr(thinking), "display").Exists() {
			if cut, ok := wire.ThinkingDisplayCut(thinking, true); ok && !bytes.Equal(cut, thinking) {
				edits = append(edits, edit{thinkingAt, cut})
			}
		}
	}
	if len(edits) == 0 {
		return nil, nil, false
	}
	name, _ := json.Marshal(model)
	edits = append(edits, edit{modelAt, name})
	slices.SortFunc(edits, func(a, b edit) int { return a.index - b.index })
	size := len(body)
	for _, e := range edits {
		size += len(e.value) - len(value(e.index))
	}

	out := make([]byte, 0, size)
	out = append(out, body[:lead]...)
	shifted := make([]fastjson.Span, len(members))
	at, delta, next := 0, 0, 0
	for i, m := range members {
		span := fastjson.Span{K0: m.K0 + delta, K1: m.K1 + delta, V0: m.V0 + delta}
		if next < len(edits) && edits[next].index == i {
			replacement := edits[next].value
			out = append(out, raw[at:m.V0]...)
			out = append(out, replacement...)
			at = m.V1
			delta += len(replacement) - (m.V1 - m.V0)
			next++
		}
		span.V1 = m.V1 + delta
		shifted[i] = span
	}
	out = append(out, raw[at:]...)
	return out, &fastjson.LongFacts{N: len(out), Valid: true, Members: shifted}, billed
}
