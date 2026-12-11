package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
)

func NoCommit(said string) string {
	said = strings.Join(strings.Fields(said), " ")
	if said == "" {
		return "commit message: the model answered with no text, so Codex got no message"
	}
	if r := []rune(said); len(r) > 80 {
		said = string(r[:80]) + "…"
	}
	return "commit message: no usable text in the model's answer, so Codex got none: " + said
}

// TitleCheckKey holds, in a request's context, what serve asks of the
// reply it relayed before it records the call: the reason it fails its
// caller although the vendor answered, or "".
type TitleCheckKey struct{}

type TitleShapeKey struct{}

// ReplyTitleShape is the exact schema used by the title wrapper, or nil for a
// native reply. Inference must fingerprint the title the caller actually gets.
func ReplyTitleShape(ctx context.Context) *TitleShape {
	shape, _ := ctx.Value(TitleShapeKey{}).(*TitleShape)
	return shape
}

// ReplyCheck is the check a request's context holds for serve, if any.
func ReplyCheck(ctx context.Context) func(reply string) string {
	f, _ := ctx.Value(TitleCheckKey{}).(func(string) string)
	return f
}

// TitleTool is the one tool a title request is sent with: the
// set_thread_title a Codex title hook offers (#4942), whose call is the
// title. The thread's other tools are its own turns'; offered on a title,
// a model may call one, or end the turn with no message at all, and Codex
// gets no title (#6910, #9096).
const TitleTool = "set_thread_title"

// sideToolsKey holds, in the context of a side turn magpie answers by a
// model of its choosing (codexTitle, codexShaped, codexPrediction), the
// one tool the turn keeps, "" for none: each try that isn't sent in
// Codex's own shape is sent with no other (attempt, codexSideBody).
type sideToolsKey struct{}

// WithSideTools marks ctx as a side turn's that keeps the tool keep alone.
func WithSideTools(ctx context.Context, keep string) context.Context {
	return context.WithValue(ctx, sideToolsKey{}, keep)
}

// SideTools is the tool a side turn's request keeps, and whether ctx is
// one's at all.
func SideTools(ctx context.Context) (keep string, ok bool) {
	keep, ok = ctx.Value(sideToolsKey{}).(string)
	return keep, ok
}

// PredictionWantsObject is whether a composer_predictions request asks
// for the {"suggestion": …} object: in its text.format's schema, as the
// Codex app's hidden turn did, or in the words of the turn that asks for
// the prediction, as the app's thread/sample prompt does ("Return only
// JSON matching this schema: {…"suggestion"…}"). A client that asks for
// neither wants the message itself: Orca's prompt asks for "only that
// message", or NO_PREDICTION, and shows the text Codex's thread/sample
// hands it as the suggestion, so {"suggestion":null} landed in its
// composer as words (#8017). Only the turn's own input is read, from the
// last item back to the conversation it forks: a "suggestion" quoted
// earlier in the thread asks for nothing. A body that can't be read keeps
// the object, the strict rule.
func PredictionWantsObject(body []byte) bool {
	var q struct {
		Text struct {
			Format struct {
				Schema struct {
					Properties map[string]json.RawMessage `json:"properties"`
				} `json:"schema"`
			} `json:"format"`
		} `json:"text"`
		Input json.RawMessage `json:"input"`
	}
	if json.Unmarshal(body, &q) != nil {
		return true
	}
	if _, ok := q.Text.Format.Schema.Properties["suggestion"]; ok {
		return true
	}
	var items []map[string]any
	if json.Unmarshal(q.Input, &items) != nil {
		var one string
		if json.Unmarshal(q.Input, &one) == nil {
			return strings.Contains(one, `"suggestion"`)
		}
		return true
	}
	for i := len(items) - 1; i >= 0; i-- {
		typ, _ := items[i]["type"].(string)
		role, text := ItemText(items[i])
		if (typ != "" && typ != "message") || (role != "user" && role != "developer" && role != "system") {
			break
		}
		if strings.Contains(text, `"suggestion"`) {
			return true
		}
	}
	return false
}

// NoPredictionWord is what Orca's prompt asks for when the user is done
// (stablyai/orca src/main/codex/structured/turns/codex-composer-predictions.ts).
const NoPredictionWord = "NO_PREDICTION"

// NoSuggestion is the reply that predicts nothing, which Codex shows as
// no prediction.
const NoSuggestion = `{"suggestion":null}`

func PredictionItem(id, text string) map[string]any {
	return map[string]any{"type": "message", "id": "msg_" + strings.TrimPrefix(id, "resp_"), "role": "assistant", "status": "completed",
		"content": []any{map[string]any{"type": "output_text", "text": text, "annotations": []any{}}}}
}

func NoPrediction(said string) string {
	said = strings.Join(strings.Fields(said), " ")
	if said == "" {
		return "prediction: the model answered with no text, so Codex got no prediction"
	}
	if r := []rune(said); len(r) > 80 {
		said = string(r[:80]) + "…"
	}
	return "prediction: no {\"suggestion\"} in the model's answer, so Codex got none: " + said
}

func NoSummary(said string) string {
	said = strings.Join(strings.Fields(said), " ")
	if said == "" {
		return "summary: the model answered with no text, so Codex got no summary"
	}
	if r := []rune(said); len(r) > 80 {
		said = string(r[:80]) + "…"
	}
	return "summary: no summary in the model's answer, so Codex got none: " + said
}

func NoDescription(said string) string {
	said = strings.Join(strings.Fields(said), " ")
	if said == "" {
		return "description: the model answered with no text, so Codex got no description"
	}
	if r := []rune(said); len(r) > 80 {
		said = string(r[:80]) + "…"
	}
	return "description: no description in the model's answer, so Codex got none: " + said
}

// MessageText is the text of a reply's messages, its reasoning left out.
func MessageText(res CompactResult) string {
	var said strings.Builder
	for _, o := range res.Output {
		if o.Type != "message" {
			continue
		}
		for _, c := range o.Content {
			said.WriteString(c.Text)
		}
	}
	return said.String()
}

// NoTitle is why an answer to a title request gave Codex no title: what
// the Routing and Usage views say of it, with the start of what the model
// said.
func NoTitle(said string) string {
	said = strings.Join(strings.Fields(said), " ")
	if said == "" {
		return "title: the model answered with no text, so Codex got no title"
	}
	if r := []rune(said); len(r) > 80 {
		said = string(r[:80]) + "…"
	}
	return "title: no title in the model's answer, so Codex got none: " + said
}

// WriteTitleReply streams a finished Responses reply with these output
// items, as the ChatGPT backend streams one to Codex.
func WriteTitleReply(w http.ResponseWriter, id string, out []any, used json.RawMessage) {
	WriteTitleEnd(w, id, out, used, "completed", nil)
}

// WriteTitleEnd streams a Responses reply that ended so: "completed", or
// "incomplete" for why in details, the one terminal event
// response.<status>.
func WriteTitleEnd(w http.ResponseWriter, id string, out []any, used json.RawMessage, status string, details json.RawMessage) {
	if out == nil {
		out = []any{}
	}
	done := map[string]any{"id": id, "object": "response", "status": status, "output": out}
	if len(used) > 0 {
		done["usage"] = used
	}
	if status != "completed" {
		if len(details) == 0 || string(details) == "null" {
			details = json.RawMessage(`{"reason":"unknown"}`)
		}
		done["incomplete_details"] = details
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	w.WriteHeader(200)
	evs := []map[string]any{{"type": "response.created", "response": map[string]any{"id": id, "object": "response", "status": "in_progress", "output": []any{}}}}
	for i, it := range out {
		evs = append(evs, map[string]any{"type": "response.output_item.added", "output_index": i, "item": it},
			map[string]any{"type": "response.output_item.done", "output_index": i, "item": it})
	}
	evs = append(evs, map[string]any{"type": "response." + status, "response": done})
	for _, ev := range evs {
		b, _ := json.Marshal(ev)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev["type"], b)
	}
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

// TitleShape is the object a title request's text.format asks for: its
// string properties' bounds and which are required. Codex 0.160's TUI asks
// for {"title"} alone; another of its builds for a description beside the
// title, both required and nothing else allowed (#743: magpie gave it the
// title alone, so it kept the first message as the thread's name).
type TitleShape struct {
	Properties map[string]struct {
		Type      string `json:"type"`
		MaxLength int    `json:"maxLength"`
	} `json:"properties"`
	Required []string `json:"required"`
}

// TitleShapeOf is the shape a Responses request's text.format.schema asks
// for, the zero shape (a title) when it names none.
func TitleShapeOf(body []byte) TitleShape {
	var q struct {
		Text struct {
			Format struct {
				Schema TitleShape `json:"schema"`
			} `json:"format"`
		} `json:"text"`
	}
	json.Unmarshal(body, &q)
	return q.Text.Format.Schema
}

// The labels a model may put its answer under, as a key of its JSON or
// before a colon, in English or in the conversation's language: Codex asks
// for the title, the description and the summary in that language.
var (
	TitleLabels       = []string{"title", "标题", "標題", "题目", "題目", "タイトル", "見出し", "제목"}
	DescriptionLabels = []string{"description", "描述", "说明", "說明", "説明", "설명"}
	SummaryLabels     = []string{"summary", "摘要", "总结", "總結", "要約", "요약"}
)

// Unlabelled is t without a label of labels at its start, case aside,
// when a colon of either width follows it. A label alone, or a word that
// starts with one (标题党), stays.
func Unlabelled(t string, labels []string) string {
	for _, label := range labels {
		if len(t) < len(label) || !strings.EqualFold(t[:len(label)], label) {
			continue
		}
		rest := strings.TrimLeft(t[len(label):], " ")
		if after, ok := strings.CutPrefix(rest, ":"); ok {
			return strings.TrimSpace(after)
		}
		if after, ok := strings.CutPrefix(rest, "："); ok {
			return strings.TrimSpace(after)
		}
	}
	return t
}

// Labelled is the string fields holds under one of labels: an exact key
// first, in labels' order ("title" before "标题"), then a key that differs
// only in case, the first in sorted order, so the answer never depends on
// Go's map order. An exact key holding "" is that answer.
func Labelled(fields map[string]any, labels []string) (string, bool) {
	for _, label := range labels {
		if v, ok := fields[label].(string); ok {
			return v, true
		}
	}
	keys := slices.Sorted(maps.Keys(fields))
	for _, label := range labels {
		for _, k := range keys {
			if v, ok := fields[k].(string); ok && strings.EqualFold(k, label) {
				return v, true
			}
		}
	}
	return "", false
}
