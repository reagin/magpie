package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/gwtest"
	"github.com/yetone/magpie/internal/provider"
)

// A request's messages decoded as raw values, as each of its readers
// decodes them (the images, the conversation's id, the prompt, the edits),
// are the body's own bytes while it is served, not a copy each: a 1.5 MB
// body allocated ~60 MB on its way through a group, and three agents
// sending such bodies held the heap at ~310 MB. Once the request is done,
// a decode copies again, and an append to a shared value never writes into
// the body.
func TestRequestBodyRawValuesShareIt(t *testing.T) {
	before := fastjson.HeldCount()
	sent := gwtest.PromptBody(t.Name())
	ctx, done := context.WithCancel(context.Background())
	r := httptest.NewRequest("POST", "/v1/chat/completions", bytes.NewReader(sent)).WithContext(ctx)
	body, ok := serverOf(t).readRequestBody(httptest.NewRecorder(), r, provider.Chat, 0)
	if !ok {
		t.Fatal("body not read")
	}
	var q struct {
		Messages []json.RawMessage `json:"messages"`
	}
	if err := fastjson.Decode(body, &q); err != nil || len(q.Messages) != 1 {
		t.Fatalf("decode: %v, %d messages", err, len(q.Messages))
	}
	if !gwtest.SharesBody(q.Messages[0], body) {
		t.Fatal("a message decoded from the request's body while it is served is a copy of it")
	}
	var m map[string]json.RawMessage
	if err := fastjson.Decode(q.Messages[0], &m); err != nil || !gwtest.SharesBody(m["content"], body) {
		t.Fatalf("a value decoded from a shared one is a copy (%v)", err)
	}
	var small struct {
		Model json.RawMessage `json:"model"`
	}
	if err := fastjson.Decode(body, &small); err != nil || gwtest.SharesBody(small.Model, body) {
		t.Fatalf("a small value shares the body, which it would keep alive if kept (%v)", err)
	}
	// the body whole, shared twice: an append to one never shows in the
	// other, through the room past the body's end
	var w1, w2 json.RawMessage
	if fastjson.Decode(body, &w1) != nil || fastjson.Decode(body, &w2) != nil || !gwtest.SharesBody(w1, body) {
		t.Fatal("the body decoded whole is not shared")
	}
	a1, a2 := append(w1, 'x'), append(w2, 'y')
	if a1[len(body)] != 'x' || a2[len(body)] != 'y' {
		t.Fatal("two appends to the shared body wrote over each other")
	}
	kept := bytes.Clone(body)
	_ = append(m["content"], `,"x"`...)
	if !bytes.Equal(body, kept) {
		t.Fatal("an append to a shared value wrote into the body")
	}

	done()
	for deadline := time.Now().Add(5 * time.Second); fastjson.HeldCount() > before; {
		if time.Now().After(deadline) {
			t.Fatal("the body is still held after its request ended")
		}
		time.Sleep(time.Millisecond)
	}
	q.Messages = nil
	if err := fastjson.Decode(body, &q); err != nil || gwtest.SharesBody(q.Messages[0], body) {
		t.Fatalf("a body whose request ended is still shared (%v)", err)
	}
}
