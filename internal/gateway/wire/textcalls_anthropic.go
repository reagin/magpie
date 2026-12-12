package wire

import (
	"encoding/json"

	"github.com/yetone/magpie/internal/gateway/fastjson"
)

// MessagesEvent is a Messages stream event of v.
func MessagesEvent(typ string, v any) []byte {
	b, _ := fastjson.MarshalPlain(v)
	return []byte("event: " + typ + "\ndata: " + string(b) + "\n\n")
}

// HasReview reports whether a stream's message_delta delta carries auto
// mode's review results.
func HasReview(delta json.RawMessage) bool {
	var d map[string]json.RawMessage
	if fastjson.Decode(delta, &d) != nil {
		return false
	}
	_, ok := d["safeguard_results"]
	return ok
}

func MustPlain(v any) json.RawMessage {
	b, _ := fastjson.MarshalPlain(v)
	return b
}
