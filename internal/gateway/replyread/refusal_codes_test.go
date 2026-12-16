package replyread

import (
	"testing"

	"github.com/yetone/magpie/internal/gateway/wire"
)

// The vendors' words for their filter refusing, beside OpenAI's and
// Anthropic's: Zhipu's, DashScope's and Volcengine Ark's.
func TestSensitiveContentRefusals(t *testing.T) {
	for _, raw := range []string{
		`{"error":{"code":"1301","message":"系统检测到输入或生成内容可能包含不安全或敏感内容"}}`,
		`{"error":{"code":"data_inspection_failed","type":"data_inspection_failed","message":"Input data may contain inappropriate content."}}`,
		`{"code":"DataInspectionFailed","message":"Output data may contain inappropriate content."}`,
		`{"error":{"code":"OutputTextSensitiveContentDetected","message":"The request failed because the output text may contain sensitive information."}}`,
		`{"error":{"code":"InputTextSensitiveContentDetected","message":"x"}}`,
	} {
		if _, ok := PolicyRefusal([]byte(raw)); !ok {
			t.Errorf("not a refusal: %s", raw)
		}
	}
	for _, raw := range []string{
		`{"error":{"code":"1301","message":"rate limited"}}`,
		`{"error":{"code":"1113","message":"余额不足"}}`,
	} {
		if _, ok := PolicyRefusal([]byte(raw)); ok {
			t.Errorf("a refusal: %s", raw)
		}
	}
	if wire.StopFromChat("sensitive") != "filter" {
		t.Error("Zhipu's sensitive is not the filter's stop")
	}
	if wire.StopFromChat("content-filter") != "filter" {
		t.Error("xiaomi's hyphenated content-filter is not the filter's stop")
	}
	if wire.StopFromAnthropic("content-filter") != "filter" {
		t.Error("an Anthropic-shaped relay's hyphenated content-filter is not the filter's stop")
	}
}
