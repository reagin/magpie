package classify

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
)

// Levels are the efforts Jev chooses among, with what each is for,
// lowest first.
var Levels = []struct{ Effort, What string }{
	{"low", "Little to think about: a greeting, a question answered from what is already known, a mechanical or one-line change, running a command"},
	{"medium", "Some thought: an ordinary bug fix or a small feature in code already understood"},
	{"high", "Careful thought: a change across several files, a bug whose cause is not known yet, a design choice with trade-offs"},
	{"xhigh", "Deep thought: a subtle bug (concurrency, performance, security), an architecture or algorithm to design, a long multi-step plan"},
}

// before is what the classifier said of a conversation's turn before, and
// what was said in it (turnBefore): a short follow-up (继续, fix that) says
// little of its own, and is judged with what it follows.
type Before struct {
	Intent string // one of the intents asked about now, or ""
	Effort string // the reasoning picked for it, or ""
	User   string // the user's message before this one (userSaid), cut to PriorCap; "" for none
	Reply  string // the assistant's last words before this message, its text alone, cut to PriorCap; "" for none
	// Task: the conversation's first user message, the task it began
	// with (openingTask), cut to OpeningCap; "" when that is the message
	// itself or User
	Task string
	// Tools: the agent's latest tool calls since the user's message
	// before, each with what it gave back, one line each (priorTools);
	// "" for none
	Tools string
	// Images: how many images the user's message comes with (saidImages),
	// which the classifier is told: "what's wrong in this screenshot"
	// reads as easy by its words alone. It is not shown them unless the
	// group asks for it (Thumb), so by default it costs no image tokens
	// and no image of the user's leaves for it
	Images int
	// Thumb: the first image the message sends inline, made small
	// (saidThumb), as a data URL, when the group shows its classifier
	// the image (provider.Group.ClassifyImage); "" otherwise. Shown only
	// to a classifier asked in words that takes images (classifierSees,
	// askClassifierIn); one that doesn't is told the count alone. Part
	// of the question, so of classify's key.
	Thumb string
	// Then: how many of the group's classifiers are left to ask after
	// this one should it not answer (Group.Classifiers). One with others
	// after it has no patience for its accounts' rests (askChat), so the
	// next is asked at once. Each is given the whole classifier wait
	// (askWaited). Not part of the question: an answer is the
	// same wherever in the list it was asked.
	Then int
	// Prompt: the asking group's own instructions for a classifier asked
	// in words (provider.Group.ClassifyPrompt), in place of magpie's
	// (System); "" for magpie's. Part of the question, so of
	// classify's key: the same message under other instructions is
	// asked again. A decision model (Jev) is asked its intent and level
	// questions by them too (intentAsk, levelAsk).
	Prompt string
}

// verdict is what a classifier said.
type Verdict struct {
	Intent string // "" for none
	// Said: the answer as it said it — a chat model's number, or the
	// choice a decision model named — kept even when no intent came of
	// it, so the trace tells "said none" from an answer the rules
	// couldn't take (#4598)
	Said string
	// Topic: the answer is of topics a message may be none of (a decision
	// model's intent answer), not levels every message is at. Jev's
	// likeliest intent is kept in Intent as it said it, and the group's
	// own sure of it applied where it is known (intentOf): a chat model's
	// answer is already the one of it that counts.
	Topic  bool
	Effort string  // the reasoning the turn wants; "" when not asked
	Score  float64 // how hard the classifier took the turn to be, from 0 (low) to 3 (xhigh)
	Sure   float64 // how confident Jev was of the intent, from 0 to 1
}

// AnswerError is a classifier that answered, but not with one of the
// numbers: it is up, so it isn't left to rest for it.
type AnswerError struct{ Err error }

func (e AnswerError) Error() string { return e.Err.Error() }

// EffortFailed is a chat classifier that told the message's intent but
// not how hard the turn is, asked in a call of its own: the intent still
// holds, and the turn reasons as the agent asked. It answered, so it
// isn't left to rest for it, which would leave the next turns' intents
// unasked too. (@zyh6036 on X: with the group's reasoning on auto, every
// turn of Codex, which always asks for an effort, lost its intent this
// way and stayed on the classifier's own model; Pi asks for none.)
type EffortFailed struct{ Err error }

func (e EffortFailed) Error() string { return e.Err.Error() }

func (e EffortFailed) Unwrap() error { return e.Err }

// IntentFailed is a decision model that rated how hard the turn is but
// declined, or didn't answer, which kind the message is (OpenAI's
// Decisions API answering the question {"type":"refusal"}): the effort
// holds, and the turn's route says why no intent came of it, as for a
// classifier that couldn't say. It answered, so it isn't left to rest,
// nor its answer kept for the next turn with the same words.
// (zyh6036 on X: such turns went to the group's first member, the route
// saying the classifier said none.)
type IntentFailed struct{ Err error }

func (e IntentFailed) Error() string { return e.Err.Error() }

func (e IntentFailed) Unwrap() error { return e.Err }

// CutMiddle is text with its middle left out when it is longer than
// head+tail runes.
func CutMiddle(text string, head, tail int) string {
	if r := []rune(text); len(r) > head+tail {
		return string(r[:head]) + "\n…\n" + string(r[len(r)-tail:])
	}
	return text
}

// PriorCap is how much of each of the turn before's two texts the
// classifier is told (turnBefore), in runes: a quarter of the message's
// own 4000 (userText), so the two together add at most half of what the
// message may, and room for a request or an answer's last paragraph.
const PriorCap = 1000

// OpeningCap is how much of a conversation's first user message the
// classifier is told (openingTask), in runes: half of the message's own
// 4000 (userText). A task is often asked for in a spec of a few thousand
// characters whose middle says what makes it hard; 600 kept its first
// 450 and last 150 and lost that middle. Switchyard's judge is told it
// whole, its escalation 4000 runes of it. The classifier reads at most
// 1400 runes more a turn than at 600: a few hundred tokens of input.
const OpeningCap = 2000

// imagesNote is what a classifier asked in words is told of the images
// the message comes with (before.Images), after it, shown the first of
// them made small (before.Thumb) or not; "" for none.
func imagesNote(n int, shown bool) string {
	switch {
	case n == 1 && shown:
		return "The message comes with an image, shown after this text, made small.\n\n"
	case n > 1 && shown:
		return fmt.Sprintf("The message comes with %d images; the first is shown after this text, made small.\n\n", n)
	case n == 1:
		return "The message comes with an image, not shown here.\n\n"
	case n > 1:
		return fmt.Sprintf("The message comes with %d images, not shown here.\n\n", n)
	}
	return ""
}

// AssistantSaid is the text an assistant message holds: no tool call,
// thinking or search in it.
func AssistantSaid(m ir.Message) string {
	var said []string
	for _, p := range m.Parts {
		if p.Kind == ir.Text {
			if t := strings.TrimSpace(p.Text); t != "" {
				said = append(said, t)
			}
		}
	}
	return strings.Join(said, "\n")
}

// Prompt is magpie's own instructions to a classifier asked in
// words. It names no kind of assistant: magpie serves any agent, and a
// "coding assistant" framing led a classifier to judge a chat, a story or
// a translation by what a coder would ask (sloceanxc on X).
const Prompt = "You sort a user's message, sent to an AI assistant, into one of several kinds. " +
	"Given numbered kinds and the user's message, answer with the number of the kind that fits the message best. " +
	"The kinds may be topics, or levels such as how hard or how big a request is; " +
	"when they are levels, every message has one, a greeting or a question about the assistant included. " +
	"Answer 0 only when the message is plainly none of the kinds. Answer with the number only."

// classifyAnswer is what follows a group's own instructions (before.Prompt):
// the answer ReadIntent reads, a number, and nothing of magpie's way of
// judging, which the user's words replace.
const classifyAnswer = "The user's message comes with numbered kinds. " +
	"Answer with the number of the kind the message is by the instructions above, or 0 when it is none of them. " +
	"Answer with the number only."

// System is the system prompt a classifier asked in words is sent:
// the group's own instructions, when it has any, then how to answer;
// magpie's own otherwise.
func System(prompt string) string {
	if prompt = strings.TrimSpace(prompt); prompt == "" {
		return Prompt
	}
	return prompt + "\n\n" + classifyAnswer
}

// Body is the Chat request asking model which of intents text is,
// at effort when it isn't "". A model that reasons does so before it
// answers, and how long varies: 2048 leaves room for that and the number.
// When the turn before was one of intents (prev), it is told so: "go on"
// says nothing of its own, and is of the kind of what it goes on with.
// What was said before the message (prev.User, prev.Reply) goes with it,
// as Jev's state carries it (jevState).
func Body(model, effort string, intents []string, prev Before, text string) []byte {
	var b strings.Builder
	b.WriteString("Kinds:\n")
	for i, in := range intents {
		fmt.Fprintf(&b, "%d. %s\n", i+1, in)
	}
	writePrior(&b, prev)
	if i := slices.Index(intents, prev.Intent); i >= 0 {
		fmt.Fprintf(&b, "\nThe user's message before this one, in the same conversation, was of kind %d. "+
			"A message that only carries on from it — go on, yes, do it, fix that — is of kind %d too; "+
			"one that asks for something of its own is of the kind that fits it.\n", i+1, i+1)
	}
	if k := slices.Index(intents, RedoKind(intents, prev)); k >= 0 {
		fmt.Fprintf(&b, "\nA message that says the assistant's last reply was wrong, didn't work or missed what was asked, "+
			"or asks again for something already asked, is of kind %d, even when it is short or otherwise only carries on.\n", k+1)
	}
	b.WriteString("\nThe user's message:\n<message>\n")
	b.WriteString(text)
	b.WriteString("\n</message>\n\n")
	b.WriteString(imagesNote(prev.Images, prev.Thumb != ""))
	if strings.TrimSpace(prev.Prompt) == "" {
		b.WriteString("The number of the kind that fits it best (0 only if none does):")
	} else {
		b.WriteString("The number of its kind (0 for none):")
	}
	req := map[string]any{
		"model": model,
		"messages": []map[string]any{
			{"role": "system", "content": System(prev.Prompt)},
			{"role": "user", "content": classifyContent(b.String(), prev.Thumb)},
		},
		"stream":      false,
		"temperature": 0,
		"max_tokens":  2048,
	}
	if effort != "" {
		req["reasoning_effort"] = effort
	}
	body, _ := json.Marshal(req)
	return body
}

// RedoKind is the kind a message saying the last reply failed is of: the
// smart template's hard one, when the classifier chooses between its two
// (provider.IntentHard and IntentEasy) by magpie's own instructions and
// there was a reply to be unhappy with; "" otherwise. A correction often
// reads as a follow-up (还是不行, that didn't work) that would carry on
// the turn before's kind, while the user saying the last answer failed
// is the best sign the next one is hard too (Applied Compute's Shift-1:
// a message with negative feedback is followed by another 1.6 times as
// often), and a turn left on the cheap model that failed once is likely
// to fail again. Intents a user wrote, and a group's own instructions,
// judge as they say.
func RedoKind(intents []string, prev Before) string {
	if strings.TrimSpace(prev.Prompt) != "" || prev.Reply == "" ||
		!slices.Contains(intents, provider.IntentHard) || !slices.Contains(intents, provider.IntentEasy) {
		return ""
	}
	return provider.IntentHard
}

// writePrior tells a classifier asked in words what was said before the
// message (turnBefore), when anything was: a short follow-up is judged
// with what it follows.
func writePrior(b *strings.Builder, prev Before) {
	if prev.Task == "" && prev.User == "" && prev.Reply == "" && prev.Tools == "" {
		return
	}
	b.WriteString("\nWhat came before the user's message, in the same conversation, to judge a short follow-up (go on, yes, fix that) by:\n")
	if prev.Task != "" {
		b.WriteString("The user's first message in the conversation, the task it began with:\n<opening_task>\n" + prev.Task + "\n</opening_task>\n")
	}
	if prev.User != "" {
		b.WriteString("<previous_user_message>\n" + prev.User + "\n</previous_user_message>\n")
	}
	if prev.Reply != "" {
		b.WriteString("<previous_assistant_reply>\n" + prev.Reply + "\n</previous_assistant_reply>\n")
	}
	if prev.Tools != "" {
		// how the work went: a follow-up to a failure is more work left
		// than its few words say
		b.WriteString("The assistant's latest tool calls, each with what it gave back, oldest first:\n<recent_tool_results>\n" + prev.Tools + "\n</recent_tool_results>\n")
	}
}

var firstNumber = lazyre.New(`\d+`)

// ReadIntent is the intent a classifier's answer names: its first number,
// 0 for none. The number is given back as it was said (said), so the
// trace tells what a classifier that said none answered (#4598).
func ReadIntent(answer string, intents []string) (string, string, error) {
	n, err := strconv.Atoi(firstNumber.FindString(answer))
	if err != nil || n < 0 || n > len(intents) {
		a := []rune(strings.TrimSpace(answer))
		if len(a) > 80 {
			a = append(a[:80], '…')
		}
		return "", "", AnswerError{Err: fmt.Errorf("it answered %q, not a number from 0 to %d", string(a), len(intents))}
	}
	said := strconv.Itoa(n)
	if n == 0 {
		return "", said, nil
	}
	return intents[n-1], said, nil
}

// AskEffort is the reasoning model is asked to classify at: none,
// reasoning off, which each request fits to what its model and wire take
// (tangtang969 on X: a classifier that doesn't think answers sooner).
// Anthropic's API is sent thinking disabled and Gemini's its off budget,
// or least level, where the lowest level on the model's list asked them to
// think before; a Chat or Responses model without none is asked its
// lowest (fitFor, ir.EffortOf), and one that turns off away is asked again at
// its lowest and remembered (forwardTranslated, passthrough). A model
// whose levels aren't known is asked for none too, as auto mode's
// classifier is (fitAutoModeClassifier): left to its vendor, one that
// reasons did so at its default. "" for a model the user said takes no
// reasoning ask (Reasonless), and for one that isn't a provider's model (a
// routing group), left to it.
func AskEffort(model string) string {
	p, m, ok := provider.Resolve(model)
	if !ok || provider.Reasonless(p.ID, m) {
		return ""
	}
	return "none"
}

// EffortField is the classifier's effort (AskEffort)
// remembered in unfit for a model whose upstream turned the field away.
func EffortField(model string) string { return "classifier effort\x00" + model }

const EffortPrompt = "You judge how much reasoning an AI assistant needs to handle a user's message well. " +
	"Given numbered levels and the user's message, answer with the number of the level it needs. Answer with the number only."

// EffortBody is the Chat request asking model how hard text is to think
// about, one of Levels by number. When the turn before was given a
// level (prev), a message that only carries on from it needs that one.
func EffortBody(model, effort string, prev Before, text string) []byte {
	var b strings.Builder
	b.WriteString("Levels:\n")
	was := 0
	for i, l := range Levels {
		fmt.Fprintf(&b, "%d. %s: %s\n", i+1, l.Effort, l.What)
		if l.Effort == prev.Effort {
			was = i + 1
		}
	}
	writePrior(&b, prev)
	if was > 0 {
		fmt.Fprintf(&b, "\nThe user's message before this one, in the same conversation, needed level %d. "+
			"A message that only carries on from it — go on, yes, do it — needs level %d too.\n", was, was)
	}
	b.WriteString("\nThe user's message:\n<message>\n")
	b.WriteString(text)
	b.WriteString("\n</message>\n\n")
	b.WriteString(imagesNote(prev.Images, prev.Thumb != ""))
	b.WriteString("The number of the level it needs:")
	req := map[string]any{
		"model": model,
		"messages": []map[string]any{
			{"role": "system", "content": EffortPrompt},
			{"role": "user", "content": classifyContent(b.String(), prev.Thumb)},
		},
		"stream":      false,
		"temperature": 0,
		"max_tokens":  2048,
	}
	if effort != "" {
		req["reasoning_effort"] = effort
	}
	body, _ := json.Marshal(req)
	return body
}

// ReadEffort is the level a classifier's answer names by number, and its
// score as Jev gives one (0 for low to 3 for xhigh).
func ReadEffort(answer string) (string, float64, error) {
	n, err := strconv.Atoi(firstNumber.FindString(answer))
	if err != nil || n < 1 || n > len(Levels) {
		a := []rune(strings.TrimSpace(answer))
		if len(a) > 80 {
			a = append(a[:80], '…')
		}
		return "", 0, AnswerError{Err: fmt.Errorf("it answered %q, not a level from 1 to %d", string(a), len(Levels))}
	}
	return Levels[n-1].Effort, float64(n - 1), nil
}
