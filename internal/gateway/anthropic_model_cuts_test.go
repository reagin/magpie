package gateway

import (
	"bytes"
	"strings"
	"testing"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/provider"
)

const testBillingLine = "x-anthropic-billing-header: cc_version=2.1.325.382; cch=12345;"

func TestAnthropicModelCutsMatchSequentialEdits(t *testing.T) {
	const model, upstream = "magpie-alias", "deepseek-v4-flash"
	prompt := fastjson.Text(strings.Repeat("You are Claude Code. Use <tools> & read files. ", 900))
	messages := `"messages":[{"role":"user","content":"hi \u003cthere\u003e"}],"pad":` + prompt
	modelField := `"model":"` + model + `"`
	blocks := `"system":[ {"type":"text","text":"` + testBillingLine + `"} , {"type":"text","text":` + prompt + `} ]`
	display := `"thinking":{"type":"adaptive","display":"omitted"}`
	for _, tc := range []struct {
		name, fields     string
		billing, display bool
	}{
		{"normal", modelField + `,` + blocks + `,` + display, true, true},
		{"system first", blocks + `,` + modelField + `,` + display, true, true},
		{"thinking first", display + ` ,` + blocks + `,` + modelField, true, true},
		{"system string", modelField + `,"system":"` + testBillingLine + `\nYou are <x>.",` + display, true, true},
		{"header mixed with first block", modelField + `,"system":[{"type":"text","text":"` + testBillingLine + `\nYou are <x>."},null],` + display, true, true},
		{"system containing only the line", modelField + `,"system":[{"type":"text","text":"` + testBillingLine + `"}],` + display, false, true},
		{"duplicate system", blocks + `,` + modelField + `,"system":"other",` + display, false, true},
		{"duplicate thinking", modelField + `,` + blocks + `,` + display + `,"th\u0069nking":{"type":"adaptive"}`, true, false},
		{"case-folded model shadow", modelField + `,"Model":"claude-sonnet-5-5",` + blocks + `,` + display, true, false},
		{"duplicate model", modelField + `,` + blocks + `,` + display + `,"model":"claude-opus-5-5"`, true, false},
		{"escaped display", modelField + `,` + blocks + `,"thinking":{"type":"adaptive","displa\u0079":"omitted"}`, true, false},
		{"billing only", modelField + `,` + blocks, true, false},
		{"display only", modelField + `,` + display, false, true},
		{"two consecutive headers", modelField + `,"system":[{"type":"text","text":"` + testBillingLine + `"},{"type":"text","text":"` + testBillingLine + `\nInstructions"}],` + display, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(" \t{" + tc.fields + "," + messages + "} \n")
			defer fastjson.HoldScoped(body, nil)()
			want := withoutForeignDisplay(withoutBillingLine(fastjson.WithModel(body, upstream)))
			got, release, billed := rewriteModelHeldCut(body, upstream, modelCuts{billing: true, display: true})
			if release != nil {
				defer release()
			}
			if billed != tc.billing {
				t.Errorf("billing was fused: %v, want %v", billed, tc.billing)
			}
			hadDisplay := fastjson.TopGet(body, "thinking").Get("display").Exists()
			if hasDisplay := fastjson.TopGet(got, "thinking").Get("display").Exists(); hasDisplay != (hadDisplay && !tc.display) {
				t.Error("unexpected display in model rewrite")
			}
			after := got
			if !billed {
				after = withoutBillingLine(after)
			}
			cut := withoutForeignDisplay(after)
			if tc.display && &cut[0] != &after[0] {
				t.Error("display fallback copied a fused request")
			}
			if !bytes.Equal(cut, want) {
				t.Errorf("fused and sequential rewrites differ\n got %.300s\nwant %.300s", cut, want)
			}
			gjson.ParseBytes(got).ForEach(func(k, v gjson.Result) bool {
				first := gjson.GetBytes(got, gjson.Escape(k.Str))
				at, val, long := fastjson.TopRaw(got, k.Str)
				if !long || at != first.Index || string(val) != first.Raw {
					t.Errorf("%q held at %d as %.40q, is at %d as %.40q", k.Str, at, val, first.Index, first.Raw)
				}
				return true
			})
		})
	}
}

func TestPassthroughModelCutsPolicy(t *testing.T) {
	for _, tc := range []struct {
		proto       provider.Protocol
		model, wire string
		want        modelCuts
	}{
		{provider.Anthropic, "alias", "deepseek-v4-flash", modelCuts{billing: true, display: true}},
		{provider.Anthropic, "claude-opus-5-5", "deepseek-v4-flash", modelCuts{display: true}},
		{provider.Anthropic, "alias", "claude-opus-5-5", modelCuts{}},
		{provider.Anthropic, "alias", "opus-5-5", modelCuts{billing: true}},
		{provider.Chat, "alias", "deepseek-v4-flash", modelCuts{}},
		{provider.Responses, "alias", "glm-5.2", modelCuts{}},
	} {
		if got := passthroughCuts(provider.Provider{}, tc.proto, tc.model, tc.wire); got != tc.want {
			t.Errorf("%s %s to %s: %+v, want %+v", tc.proto, tc.model, tc.wire, got, tc.want)
		}
	}
}
