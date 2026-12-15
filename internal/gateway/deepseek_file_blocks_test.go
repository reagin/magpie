package gateway

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestDeepSeekFilesEachBlockItsOwn(t *testing.T) {
	s, u := dsSetup(t)
	third := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nthird image"))
	block := func(img, detail string) string {
		return `{"type":"image_url","image_url":{"url":"data:image/png;base64,` + img + `"` + detail + `}}`
	}
	body := `{"model":"deepseek/deepseek-flash","stream":false,"messages":[{"role":"user","content":[` +
		block(dsPNG1, "") + `,` + block(dsPNG2, `,"detail":"low"`) + `,` + block(third, "") + `,` + block(dsPNG1, "") + `]}]}`
	for turn := range 2 {
		if code, reply := postTo(t, s, "/v1/chat/completions", body); code != 200 {
			t.Fatalf("turn %d: %d %s", turn, code, reply)
		}
		var sent struct {
			Messages []struct {
				Content []struct {
					FileID   string          `json:"file_id"`
					ImageURL json.RawMessage `json:"image_url"`
				} `json:"content"`
			} `json:"messages"`
		}
		got := u.last("/v1/chat/completions")
		if err := json.Unmarshal([]byte(got), &sent); err != nil || len(sent.Messages) != 1 || len(sent.Messages[0].Content) != 4 {
			t.Fatalf("turn %d: sent %s (%v)", turn, got, err)
		}
		parts := sent.Messages[0].Content
		if parts[0].FileID == "" || parts[0].FileID != parts[3].FileID || parts[2].FileID == "" || parts[2].FileID == parts[0].FileID {
			t.Errorf("turn %d sent the wrong file IDs: %s", turn, got)
		}
		if !strings.Contains(string(parts[1].ImageURL), dsPNG2) {
			t.Errorf("turn %d lost the low-detail inline image: %s", turn, got)
		}
	}
}
