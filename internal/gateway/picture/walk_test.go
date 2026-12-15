package picture

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/provider"
)

func TestWalkValidatesOnlyTheRequest(t *testing.T) {
	for _, tc := range []struct {
		proto       provider.Protocol
		before, end string
	}{
		{provider.Anthropic, `{"messages":[{"role":"user","content":[{"type":"\u0069mage","source":{"type":"base64","media_type":"image/png","data":"`, `"}}]}]}`},
		{provider.Chat, `{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,`, `"}}]}]}`},
		{provider.Responses, `{"input":[{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,`, `"}]}]}`},
		{provider.Gemini, `{"contents":[{"parts":[{"functionResponse":{"parts":[{"inlineData":{"mimeType":"image/png","data":"`, `"}}]}}]}]}`},
	} {
		t.Run(string(tc.proto), func(t *testing.T) {
			payload := strings.Repeat("QUJD", 10*fastjson.MemoMin/4) + "QQ=="
			body := []byte(tc.before + payload + tc.end)
			var scans []int
			observe := func(data []byte) { scans = append(scans, len(data)) }
			fastjson.ValidScanned.Store(&observe)
			t.Cleanup(func() { fastjson.ValidScanned.Store(nil) })
			visits := 0
			out, err := Walk(tc.proto, body, func(im ImageAt) (json.RawMessage, error) {
				visits++
				if im.Src != "data:image/png;base64,"+payload {
					t.Fatal("unexpected image source")
				}
				if tc.proto == provider.Gemini && !im.Tool {
					t.Error("nested Gemini image was not marked as a tool image")
				}
				return nil, nil
			})
			if err != nil || !bytes.Equal(out, body) || visits != 1 {
				t.Fatalf("walk returned %d bytes, %d visits, %v", len(out), visits, err)
			}
			if len(scans) > 1 || len(scans) == 1 && scans[0] != len(body) {
				t.Fatalf("validation scanned lengths %v, want only body length %d", scans, len(body))
			}
		})
	}
}
