package gateway

import (
	"bytes"
	"encoding/json"

	"github.com/yetone/magpie/internal/gateway/fastjson"
)

// mistralMaxImages is the most images Mistral takes in one request: past
// it the API answers 400 "Total number of images exceeds the maximum
// allowed of 20." (regain4125 on X, Codex after 20+ screenshots). Mistral's
// docs say only that the count depends on the model, so the number is the
// one its error names.
const mistralMaxImages = 20

// mistralImageStep is how many of the oldest images go at a time once a
// request is past mistralMaxImages. Dropping only as many as the limit
// asked moved the cut by one image with every new screenshot, so the
// prompt changed from the oldest kept image on at every such turn and
// Mistral's prompt cache missed from there: a Codex conversation of 400K
// tokens and many screenshots read nearly all of it uncached each turn
// (regain4125 on X). In steps, the cut moves once in mistralImageStep
// images, and the turns between send the same prefix.
const mistralImageStep = 10

// mistralImagesLeft is the text that stands where an image was dropped.
const mistralImagesLeft = "[An earlier image is left out of this request.]"

// mistralImageLimit keeps a Chat request bound for Mistral within its image
// limit: the oldest images, mistralImageStep at a time until no more than
// mistralMaxImages are left, are replaced by a short text part, in place,
// so the turns around them stay. A request within the limit comes back
// byte for byte.
func mistralImageLimit(body []byte) []byte {
	if bytes.Count(body, []byte(`"image_url"`)) <= mistralMaxImages {
		return body
	}
	var q map[string]json.RawMessage
	if fastjson.Decode(body, &q) != nil {
		return body
	}
	var msgs []json.RawMessage
	if fastjson.Decode(q["messages"], &msgs) != nil {
		return body
	}
	type slot struct{ msg, part int }
	var images []slot
	parsed := make([]map[string]json.RawMessage, len(msgs))
	lists := make([][]json.RawMessage, len(msgs))
	for i, raw := range msgs {
		var m map[string]json.RawMessage
		if fastjson.Decode(raw, &m) != nil {
			continue
		}
		c := bytes.TrimSpace(m["content"])
		var list []json.RawMessage
		if len(c) == 0 || c[0] != '[' || fastjson.Decode(c, &list) != nil {
			continue
		}
		parsed[i], lists[i] = m, list
		for j, part := range list {
			var t struct {
				Type string `json:"type"`
			}
			if fastjson.Decode(part, &t) == nil && t.Type == "image_url" {
				images = append(images, slot{i, j})
			}
		}
	}
	if len(images) <= mistralMaxImages {
		return body
	}
	text, _ := fastjson.MarshalPlain(map[string]string{"type": "text", "text": mistralImagesLeft})
	touched := map[int]bool{}
	drop := (len(images) - mistralMaxImages + mistralImageStep - 1) / mistralImageStep * mistralImageStep
	for _, s := range images[:min(drop, len(images))] {
		lists[s.msg][s.part] = text
		touched[s.msg] = true
	}
	for i := range touched {
		parsed[i]["content"], _ = fastjson.MarshalPlain(lists[i])
		nb, err := fastjson.MarshalPlain(parsed[i])
		if err != nil {
			return body
		}
		msgs[i] = nb
	}
	q["messages"], _ = fastjson.MarshalPlain(msgs)
	nb, err := fastjson.MarshalPlain(q)
	if err != nil {
		return body
	}
	return nb
}
