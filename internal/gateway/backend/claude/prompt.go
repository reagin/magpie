package claude

import (
	"slices"
	"strings"
	"sync"

	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/picture"
	"github.com/yetone/magpie/internal/platform/lazyre"
)

// IsClaudeCodePrompt is whether system, its billing line taken off, is
// laid out as Claude Code lays out its own main prompt: one of its
// identity lines, then its prompt's opening line, then its whole security
// paragraph, then the sections after it. Each piece is matched whole and
// in its place, so an app's own prompt that names Claude Code or quotes a
// line of it, or a prompt cut short, is not taken for one. A Claude Code
// that changes any of these lines keeps the run's prompt until they are
// added here, which costs tokens and nothing else.
func IsClaudeCodePrompt(system string) bool {
	rest, ok := cutOneOf(system, claudeCodeIdentities[:], "\n")
	if !ok {
		return false
	}
	if rest, ok = cutOneOf(rest, CodeOpenings[:], ""); !ok {
		return false
	}
	rest = strings.TrimPrefix(rest, claudeCodeOpeningTail)
	if rest, ok = strings.CutPrefix(rest, "\n\n"+CodeSecurityLine+"\n"); !ok {
		return false
	}
	return strings.Contains(rest, "\n# ")
}

// cutOneOf is s after the first of prefixes it begins with, each followed
// by end.
func cutOneOf(s string, prefixes []string, end string) (string, bool) {
	for _, p := range prefixes {
		if rest, ok := strings.CutPrefix(s, p+end); ok {
			return rest, true
		}
	}
	return s, false
}

// claudeCodeIdentities are the lines Claude Code puts before every system
// prompt it sends, its own or one it was given: interactive, -p with a
// prompt appended, and -p or the Agent SDK otherwise (2.1.316, 2.1.334).
var claudeCodeIdentities = [...]string{
	"You are Claude Code, Anthropic's official CLI for Claude.",
	"You are Claude Code, Anthropic's official CLI for Claude, running within the Claude Agent SDK.",
	"You are a Claude agent, built on Anthropic's Claude Agent SDK.",
}

// CodeOpenings are the first lines of Claude Code's own main prompt,
// which comes after its identity line, a newline before it: its default,
// with an output style, and 2.1.316's rewrite. Its subagents' and title
// asks' prompts open otherwise.
var CodeOpenings = [...]string{
	"You are an agent working with the user toward their goals, using your own judgment along the way.",
	`You are an interactive agent that helps users according to your "Output Style", which describes how you should respond to user queries.`,
	"You're an interactive agent with a wide variety of powerful capabilities and tools. Please use these abilities as well as your best judgement to help the user accomplish their goals!",
}

// claudeCodeOpeningTail ends the opening line in the layout of Claude
// Code's prompt that has no Harness section.
const claudeCodeOpeningTail = " Use the instructions below and the tools available to you to assist the user."

// CodeSecurityLine is the paragraph after the opening line in every
// layout of Claude Code's main prompt (2.1.296 to 2.1.334).
const CodeSecurityLine = "IMPORTANT: Assist with authorized security testing, defensive security, CTF challenges, and educational contexts. " +
	"Refuse requests for destructive techniques, DoS attacks, mass targeting, supply chain compromise, or detection evasion for malicious purposes. " +
	"Dual-use security tools (C2 frameworks, credential testing, exploit development) require clear authorization context: " +
	"pentesting engagements, CTF competitions, security research, or defensive use cases."

// toolChoiceAsk is the client's tool choice in words, which Claude Code
// takes no flag for.
// EnvElsewhereNote follows the caller's instructions when they name a
// working directory the run is not in: Claude Code's own prompt then gives
// the gateway's computer (its platform, OS and a temp folder), the caller's
// gives the computer its tools run on, and a model told both spent tool
// calls finding out which is real (vv_nil on X, a Mac client of a Linux
// gateway). Every tool is the caller's, so the caller's is. It names no
// app and no vendor: it goes to the vendor with the prompt.
const EnvElsewhereNote = "\n\nThe environment these instructions describe (working directory, platform, OS, shell, git status) is the one every tool runs in. Where an environment given before them differs, go by these instructions; nothing has changed and there is no need to check."

// EnvElsewhereLeanNote is EnvElsewhereNote for a lean run, whose
// instructions are its system prompt: Claude Code gives its environment
// after them, in the run's first message, not before.
const EnvElsewhereLeanNote = "\n\nThe environment these instructions describe (working directory, platform, OS, shell, git status) is the one every tool runs in. Where an environment given elsewhere in this conversation differs, go by these instructions; nothing has changed and there is no need to check."

// EnvUnknownNote follows the caller's instructions when the caller is on
// another computer and names no folder: Claude Code's environment (its
// platform, OS, shell and folder) is the gateway's, which no tool runs
// on, and a model told only that one wrapped the caller's commands in the
// gateway's shell. It names no app and no vendor.
const EnvUnknownNote = "\n\nThe environment given elsewhere in this conversation (its working directory, platform, OS and shell) is not the one the tools run on: don't take a platform, shell or path for a tool call from it."

// EnvTurnsNote is EnvElsewhereNote, in either mode, for a caller whose
// environment is in its messages, not its instructions (Claude Code
// 2.1.296 and later, as a {role: "system"} message or a <system-reminder>
// in the user's turn, req.envInTurns), dir the working directory it names.
// EnvElsewhereNote pointed the model at instructions that describe no
// environment. d77da5bff then said the last environment given is the
// caller's, taking the run's own to come first; but the run's Claude Code
// gives its own as a {role: "system"} message after the run's first
// message (2.1.316, claude-opus-5-5), so after the caller's, and the model
// was pointed at the gateway's (packinggoods on Discord: a Mac client of a
// Windows gateway told to use PowerShell). Which comes last depends on
// Claude Code's version and the model, so the caller's environment is
// named by its working directory, never by its place. It names no app and
// no vendor.
func EnvTurnsNote(dir string) string {
	return "\n\nOf the environments given in this conversation (working directory, platform, OS, shell, git status), the one whose working directory is " + dir +
		" is the one every tool runs in. Any other one describes a computer no tool runs on: don't take a platform, shell or path for a tool call from it. Nothing has changed and there is no need to check."
}

// CallerContext is the context a client gives as its own before the
// conversation's first reply (contextBeforeReply), joined: Claude Code
// 2.1.296 and later send their environment, model, tools, agents, skills
// and auto mode's rules as a {role: "system"} message after the user's
// first, or (2.1.336 to a server, EnvReminder) as a <system-reminder>
// text of its own in that turn. A run goes on with the caller's
// instructions (leanSystem, an appended file, or the instructions' block
// of a run's first message), never in the human's words: typed into the
// run as one text with the user's "你好", 10,836 characters of system
// context ("You are powered by the model named …", auto mode's rules)
// went to Anthropic as the human claiming to be the system, beside the
// run's own environment, which the official client never sends
// (kitty123152 on X: Opus 5.5 fell back to Opus 5 on every new
// conversation's 你好). The same messages stand at the head of every
// later request of the conversation, so every run of it has the same
// instructions.
func CallerContext(msgs []ir.Message) string {
	var said []string
	contextBeforeReply(msgs, func(_, _ int, text string) { said = append(said, text) })
	return strings.Join(said, "\n\n")
}

// contextBeforeReply calls each with the message and part index and the
// text of each part CallerContext moves into the run's instructions: a
// system or developer message's text, and a user text that is wholly
// Claude Code's environment reminder (its body, without the tags), up to
// the first reply, call or result.
func contextBeforeReply(msgs []ir.Message, each func(i, j int, text string)) {
	for i, m := range msgs {
		if m.Role == "assistant" || slices.ContainsFunc(m.Parts, func(p ir.Part) bool {
			return p.Kind == ir.ToolCall || p.Kind == ir.ToolResult || p.Kind == ir.Thinking
		}) {
			return
		}
		for j, p := range m.Parts {
			if p.Kind != ir.Text {
				continue
			}
			if m.Role == "system" || m.Role == "developer" {
				if t := strings.TrimSpace(p.Text); t != "" {
					each(i, j, t)
				}
				continue
			}
			if env, ok := EnvReminder(p.Text); ok {
				each(i, j, env)
			}
		}
	}
}

// MovedParts is which parts of msgs CallerContext has, by message index.
func MovedParts(msgs []ir.Message) map[int]map[int]bool {
	var moved map[int]map[int]bool
	contextBeforeReply(msgs, func(i, j int, _ string) {
		if moved == nil {
			moved = map[int]map[int]bool{}
		}
		if moved[i] == nil {
			moved[i] = map[int]bool{}
		}
		moved[i][j] = true
	})
	return moved
}

// WithContext is system with the caller's context after it.
func WithContext(system string, msgs []ir.Message) string {
	if c := CallerContext(msgs); c != "" {
		if strings.TrimSpace(system) != "" {
			return strings.TrimRight(system, "\n") + "\n\n" + c
		}
		return c
	}
	return system
}

// HistoryChunk is how many messages of the history renderClaudePrompt puts
// in a block. Blocks end at the same messages in every run told the same
// conversation, so their text is the same; 20 blocks back from a run's
// mark reach a mark 320 messages earlier.
const HistoryChunk = 16

// CacheMark1h is an hour's prompt-cache mark.
func CacheMark1h() map[string]string {
	return map[string]string{"type": "ephemeral", "ttl": "1h"}
}

// HistoryOpen and historyClose wrap the turns a run started anew is told
// were answered already, before the turn it is to answer (renderClaudePrompt).
const (
	HistoryOpen = "<conversation_history>\nThe conversation so far, each turn of it answered already. " +
		"Images and files in it were sent with those earlier messages: none of them is new, and none needs answering again.\n\n"
	historyClose = "</conversation_history>\n\n<current_turn>\nThe turn to answer now:\n\n"
)

// CurrentTurnOpen is historyClose for the turn of msgs from split on. Claude
// Code notes each image of the message it is given ("[Image: source:
// …/images/1.png]", where it keeps them, or the size it showed one at) in a
// note of its own after the message, so after the turn to answer: told
// nothing of them, the model took the history's images for ones sent with
// that turn, said they were attached and opened them again (#1751). Where
// the history has images, the turn says whose the notes are.
func CurrentTurnOpen(msgs []ir.Message, split int) string {
	earlier, now := CountImages(msgs[:split]), CountImages(msgs[split:])
	switch {
	case earlier == 0:
		return historyClose
	case now == 0:
		return "</conversation_history>\n\n<current_turn>\nThe turn to answer now. Any \"[Image: …]\" notes after it are about " +
			"the images in the conversation history above, not images sent with this turn.\n\n"
	}
	return "</conversation_history>\n\n<current_turn>\nThe turn to answer now. Any \"[Image: …]\" notes after it are about " +
		"the images above in their order: the conversation history's first, then this turn's.\n\n"
}

// ImageNotesNote ends a turn whose images (a tool result's among them) all
// belong to it, where CurrentTurnOpen has no history to say whose the notes
// are. Claude Code notes each image it is given ("[Image: source:
// …/images/3.jpg]") in a note after the message, with a path in the
// gateway's temp folder. Told nothing of them, the model took the notes for
// the images, said it could not see them and quoted the paths as on
// another computer (a Discord report, v0.1.2862).
const ImageNotesNote = "(The images above, those in tool results too, are attached to this message as image content you can see. " +
	"Any \"[Image: …]\" notes after it are Claude Code's record of where it keeps them, on its own computer: " +
	"a path in one is not something to open, and the image itself is in the message.)"

// CountImages is how many images msgs carry, their tool results' among them.
func CountImages(msgs []ir.Message) int {
	n := 0
	for _, m := range msgs {
		for _, p := range m.Parts {
			if p.Kind == ir.Image {
				n++
			}
			n += len(p.Images)
		}
	}
	return n
}

// URLImages counts msgs' images known by their URL alone, which Claude
// Code's interactive mode can't be pasted: it takes an image as a file.
func URLImages(msgs []ir.Message) int {
	n := 0
	for _, m := range msgs {
		for _, p := range m.Parts {
			if p.Kind == ir.Image && p.Data == "" {
				n++
			}
			for _, im := range p.Images {
				if im.Data == "" {
					n++
				}
			}
		}
	}
	return n
}

// URLImageBytes keeps the images fetchURLImages downloaded, by URL, for
// the turns after: a conversation hands the same URLs over each turn.
var URLImageBytes = struct {
	sync.Mutex
	Got  map[string]ir.Part
	Keys []string
}{Got: map[string]ir.Part{}}

// URLImagesKept is how many downloaded images URLImageBytes keeps.
const URLImagesKept = 32

// HistoryEnd is where the turn to answer begins in msgs: the message after
// the last reply that calls no tool. 0 when there is no such reply, or
// nothing after it, and the messages are told as one turn.
func HistoryEnd(msgs []ir.Message) int {
	for j := len(msgs) - 1; j >= 0; j-- {
		if msgs[j].Role == "assistant" && !CallsTool(msgs[j]) {
			if j == len(msgs)-1 {
				return 0
			}
			return j + 1
		}
	}
	return 0
}

// WithoutBillingHeader is a system prompt without the billing line Claude
// Code puts first in its own (x-anthropic-billing-header: cc_version=…),
// whose last part is a hash of the request's first user message. Its auto
// mode classifier sends its policy, about 35k tokens, with the transcript
// so far as that message: kept, every check's instructions began with
// another line, so none was read from the cache and each check wrote all of
// it again at twice the input price, on the session's model (X, AncientTwo).
// The run's Claude Code sends its own.
func WithoutBillingHeader(system string) string {
	return BillingHeader.ReplaceAllString(system, "")
}

// BillingHeader is the line with its fields (cc_version=…; cc_entrypoint=…;
// cch=…;), which the block after follows with no newline between.
var BillingHeader = lazyre.New(`^x-anthropic-billing-header:(\s*[A-Za-z_]+=[^;\s]*;)*\s*`)

// SystemAsReminder is a system or developer message's parts as the run is
// told them in a turn, after the conversation's first reply (before it they
// go with the caller's instructions, CallerContext): each text in a
// <system-reminder>, as Claude Code puts its own context in a user turn
// and as a translated request has them after a reply (responseInstructions).
// Typed bare, the client's context read as the human's own words.
func SystemAsReminder(role string, parts []ir.Part) []ir.Part {
	if role != "system" && role != "developer" {
		return parts
	}
	out := slices.Clone(parts)
	for i, p := range out {
		if t := strings.TrimSpace(p.Text); p.Kind == ir.Text && t != "" && !strings.HasPrefix(t, "<system-reminder>") {
			out[i].Text = "<system-reminder>\n" + t + "\n</system-reminder>"
		}
	}
	return out
}

func ImageBlocks(blocks []map[string]any, text *strings.Builder, p ir.Part) []map[string]any {
	if text.Len() > 0 {
		blocks = append(blocks, map[string]any{"type": "text", "text": text.String()})
		text.Reset()
	}
	switch {
	case p.Data != "":
		mediaType, data := picture.ClaudeImage(p.MediaType, p.Data)
		blocks = append(blocks, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": mediaType, "data": data}})
	case p.URL != "":
		blocks = append(blocks, map[string]any{"type": "image", "source": map[string]any{"type": "url", "url": p.URL}})
	}
	return blocks
}

func CloseBlocks(blocks []map[string]any, text *strings.Builder) []map[string]any {
	if text.Len() > 0 {
		blocks = append(blocks, map[string]any{"type": "text", "text": text.String()})
	}
	if len(blocks) == 0 {
		blocks = append(blocks, map[string]any{"type": "text", "text": "[continue]"})
	}
	return blocks
}
