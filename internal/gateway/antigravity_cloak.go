package gateway

import (
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
)

// antigravityTurnsAway: a system prompt Antigravity answers with a 429
// "Resource has been exhausted (e.g. check quota)" whatever the quota left:
// one that carries a line of agTurnedAway anywhere in the system
// instruction, in any case, is turned away on every model (#666), and since
// 11-14 Codex's GPT-5 line in a user's turn too. magpie rewords those lines
// before they go (antigravityCloak, antigravityCloakMessages); this still tells the refusal for what it is
// when the user has the prompt sent as written, or Google turns away a copy
// someone broke up with invisible characters, so no one chases a quota that
// isn't spent.
func antigravityTurnsAway(system string) bool {
	for _, re := range agTurnedAwayRes {
		if re.MatchString(system) {
			return true
		}
	}
	return false
}

// agTurnedAway are the lines, lower-cased, that Antigravity turns a system
// instruction away for, each tried on a real account:
//   - Claude Code's billing line and the Claude Agent SDK's identity line
//     (Claude Desktop's chats) (#666);
//   - the identity lines of Codex's own prompts for its GPT-5 models
//     (gpt-5.6-sol's "You are Codex, an agent based on GPT-5. You and the
//     user share one workspace…"). Codex sends its model's prompt as the
//     conversation's first developer message, and a thread begun on a GPT
//     model keeps it when it is switched to another (/model, resume -m) or
//     forked as an agent's thread, so such a thread on an Antigravity model
//     never got an answer (Jodiezzzzzz on X, 10-27). The prompt magpie
//     handed other models until 11-01 ("You are Codex, based on GPT-5."),
//     "an AI agent based on GPT-5" and GPT-6's prompt go through. Codex's
//     prompt for a model it doesn't know, which other models carry since
//     ("You are a coding agent running in the Codex CLI"), has not been
//     tried on a real account;
//   - Hermes Agent's earlier default persona (its SOUL.md until Hermes
//     replaced it: "You are Hermes Agent, an intelligent AI assistant
//     created by Nous Research. …"), which a SOUL.md the user edited keeps
//     (zgoodz on X, 10-27). Since 11-14 it is turned away with "built by"
//     too, and as "You're Hermes Agent, …" with "created by", 3 of 3 each;
//   - since the evening of 11-14 (Lmohn39 and ZhouYimingsjtu on X), 3 of 3
//     or 5 of 5 each on a real account, on gemini-3-flash and
//     claude-sonnet-4-6 alike: "You are Hermes Agent" (today's persona,
//     "You are Hermes Agent, built by Nous Research.", and the earlier
//     one), "You are OpenCode" (each of OpenCode 2.0.25's prompts), "You
//     are a coding agent running in the Codex CLI" (Codex 0.165's prompt for
//     a model it has none of its own for) and "a coding assistant running
//     inside pi" (pi 1.5.0's default prompt). Codex's prompt for GPT-6,
//     Claude Code's, Gemini CLI's, Qwen Code's, Cline's, Kilo's, goose's,
//     Amp's, Droid's, Kimi CLI's, Aider's and Cursor's went through as
//     written.
//
// Each goes reworded with the same meaning (agSaidAs). Until 11-14 they
// went broken up by zero-width spaces, which Google let through; since then
// its check reads past invisible characters: two U+200B in each word, one
// after every character, or U+2060 instead, every line here was turned away
// 5 of 5 on a real account, and Claude Desktop's Code tab, which sends the
// billing line and whose subagents send the Agent SDK's line, got nothing
// but the refusal (hc295971796 on X, 11-14). Each rewording went through 5
// of 5. A mention of the Claude Agent SDK elsewhere ("running within the
// Claude Agent SDK") goes through as written, and is sent so.
var agTurnedAway = []string{
	agBillingLine,
	"built on anthropic's claude agent sdk",
	"you are codex, an agent based on gpt-5",
	"you are codex, a coding agent based on gpt-5",
	"an intelligent ai assistant created by nous research",
	agRFCLine,
	"you are hermes agent",
	"you are opencode",
	"you are a coding agent running in the codex cli",
	"a coding assistant running inside pi",
}

// agRFCLine is the line oh-my-pi (omp) starts its system prompt with, and
// its advisor's and live mode's (omp 18.20.0), which Antigravity turns away
// as it does the others (eric_li8983 on X, 11-14).
const agRFCLine = "rfc 2119 keywords: must, required, should, recommended, may, optional."

// agSaidAs is how each line of agTurnedAway goes, in the same order, given
// the line as it was matched with its invisible characters taken out and
// its white space as it was:
//   - Claude Code's billing line not at all, to the end of its line: it is
//     Anthropic's, and no Antigravity model reads anything in it;
//   - the Agent SDK's "built on Anthropic's Claude Agent SDK" as "built on
//     the Claude Agent SDK by Anthropic";
//   - Codex's "based on GPT-5" as "built on GPT-5";
//   - Hermes' "created by Nous Research" as "built by Nous Research", as
//     Hermes' current persona says it;
//   - omp's "keywords" as "key words", RFC 2119's own term (10 of 10 on
//     11-14, eric_li8983 on X, while a broken-up copy was turned away 1 to
//     3 times in 10);
//   - "You are Hermes Agent", "You are OpenCode" and Codex CLI's line as
//     "You're …" (5 of 5 each; Hermes' earlier persona with "built by" as
//     well, 5 of 5);
//   - pi's "running inside pi" as "running within pi" (5 of 5 on both
//     models).
var agSaidAs = []func(string) string{
	func(string) string { return "" },
	func(m string) string { return agSDKSaidAs.ReplaceAllString(m, "${1}the${2}${3} by Anthropic") },
	func(m string) string { return agBasedOn.ReplaceAllString(m, "built${1}on") },
	func(m string) string { return agBasedOn.ReplaceAllString(m, "built${1}on") },
	func(m string) string { return agCreatedBy.ReplaceAllString(m, "built${1}by") },
	func(m string) string { return agRFCSaidAs.ReplaceAllString(m, "$1 $2") },
	agYoure,
	agYoure,
	agYoure,
	func(m string) string { return agInside.ReplaceAllString(m, "within") },
}

// agYoure is m, which starts "You are", starting "You're" instead.
func agYoure(m string) string { return agYouAre.ReplaceAllString(m, "${1}'re") }

// each white space as agSpace has it, which Go's \s is not
var (
	agSDKSaidAs = lazyre.New(`(?i)^(built` + agSpace + `on` + agSpace + `)anthropic's(` + agSpace + `)(claude` + agSpace + `agent` + agSpace + `sdk)$`)
	agBasedOn   = lazyre.New(`(?i)based(` + agSpace + `)on`)
	agCreatedBy = lazyre.New(`(?i)created(` + agSpace + `)by`)
	agRFCSaidAs = lazyre.New(`(?i)(key)(words)`)
	agYouAre    = lazyre.New(`(?i)^(you)` + agSpace + `are`)
	agInside    = lazyre.New(`(?i)inside`)
)

// agSpace is a run of white space as Google's check reads it: on a real
// account on 11-14 omp's line was turned away just as well wrapped after
// any comma, with CRLF, a tab, two spaces or a no-break space between two
// of its words, so only a match that allows these finds every copy. Go's
// \s is ASCII only; this is JavaScript's \s, which the antigravity plugin
// matches with.
const agSpace = `[\s\v\p{Zs}\x{2028}\x{2029}\x{feff}]+`

// agInvisible are the characters Google's check reads past since 11-14:
// a line broken up by them is turned away as the line itself.
const agInvisible = `[\x{00ad}\x{180e}\x{200b}-\x{200f}\x{2060}-\x{2064}\x{feff}]`

var agInvisibleRe = lazyre.New(agInvisible)

// agLineRe matches line in any case, with any run of white space between
// its words and any invisible characters inside them, so a copy someone
// broke up (an older magpie, the antigravity-cloak middleware before 0.1.7)
// is found as the line. Claude Code's billing line is matched to the end of
// its line, since it goes whole.
func agLineRe(line string) *lazyre.RE {
	words := strings.Split(line, " ")
	for i, w := range words {
		var cs []string
		for _, c := range w {
			cs = append(cs, regexp.QuoteMeta(string(c)))
		}
		words[i] = strings.Join(cs, agInvisible+"*")
	}
	src := "(?i)" + strings.Join(words, agInvisible+"*"+agSpace+agInvisible+"*")
	if line == agBillingLine {
		src += `[^\n]*\n?`
	}
	return lazyre.New(src)
}

// agBillingLine is Claude Code's billing line, as agTurnedAway has it.
const agBillingLine = "x-anthropic-billing-header:"

// agTurnedAwayRes are agTurnedAway's lines as agLineRe matches them, in
// the same order.
var agTurnedAwayRes = func() []*lazyre.RE {
	res := make([]*lazyre.RE, len(agTurnedAway))
	for i, line := range agTurnedAway {
		res[i] = agLineRe(line)
	}
	return res
}()

// agSays says whether system carries line, one of agTurnedAway's.
func agSays(system, line string) bool {
	return agSaysRe(line).MatchString(system)
}

// agSaysRe is line's agTurnedAwayRes; line is one of agTurnedAway's.
func agSaysRe(line string) *lazyre.RE {
	return agTurnedAwayRes[slices.Index(agTurnedAway, line)]
}

// antigravityTurnsCodexAway says whether system carries Codex's GPT-5
// identity line that Antigravity turns away.
func antigravityTurnsCodexAway(system string) bool {
	return agSays(system, "you are codex, an agent based on gpt-5") ||
		agSays(system, "you are codex, a coding agent based on gpt-5")
}

// antigravityTurnsHermesAway says whether system carries Hermes Agent's
// persona, today's or the earlier one, that Antigravity turns away.
func antigravityTurnsHermesAway(system string) bool {
	return agSays(system, "you are hermes agent") || agSays(system, "an intelligent ai assistant created by nous research")
}

// antigravityTurnsRFCAway says whether system carries omp's RFC 2119 line.
func antigravityTurnsRFCAway(system string) bool {
	return agSays(system, agRFCLine)
}

// agReworded are paragraphs Antigravity takes but answers badly, each with
// a rewording that says the same. DeepSeek Harness's desktop app puts the
// first in every system prompt: with it word for word, gemini-4-argon
// answered most requests in about 3s at about 300 tok/s with no thinking,
// and ended after one shallow step. With only it removed, or reworded, a
// recorded DSH request was answered normally 20 of 20 times
// (magpie-community/plugins#1028, whose antigravity plugin does the same).
var agReworded = [][2]string{{
	`Tokens prefixed with @ are paths the user explicitly referenced. Relative paths resolve from the workspace root; absolute paths identify files or directories on the host. A trailing slash marks a directory: list it when its contents matter. Anything else is a file: use the read tool when its contents are needed, and do not claim to have inspected it before reading. @"..." quotes a path containing spaces.`,
	`When the user writes @ followed by a path, they are pointing at that file or folder. Relative paths start at the workspace root; absolute paths are host paths. A path ending in a slash is a folder, so list it if its contents matter; otherwise it is a file, so open it with the read tool before relying on it. Paths with spaces appear as @"...".`,
}}

// antigravityReword is system with each paragraph of agReworded in it, word
// for word, said as its rewording, and everything else as written.
func antigravityReword(system string) string {
	for _, w := range agReworded {
		system = strings.ReplaceAll(system, w[0], w[1])
	}
	return system
}

// antigravityCloak is system with each line of agTurnedAway in it said as
// agSaidAs says, wherever and in whatever case it is, broken up by
// invisible characters or not, and every other word as the agent wrote it:
// what an Antigravity account's system instruction is sent as, unless the
// user has it sent as written (Provider.PromptAsWritten).
func antigravityCloak(system string) string {
	if !antigravityTurnsAway(system) {
		return system
	}
	return agCloakLines(system, nil)
}

// agUserTurnedAway are the lines of agTurnedAway Antigravity also turns
// away in a user's turn: since 11-14 Codex's GPT-5 lines there got a bare
// 429 "Resource has been exhausted" 3 of 3 on a real account, where a
// pasted AGENTS.md or a developer message told after a reply
// (<system-reminder>) puts them, and went through reworded. The others went
// through as written there, 3 of 3 each, and so did all of them in the
// model's turns and in tool results.
var agUserTurnedAway = func() []bool {
	only := make([]bool, len(agTurnedAway))
	for i, line := range agTurnedAway {
		only[i] = strings.HasPrefix(line, "you are codex, ")
	}
	return only
}()

// agCloakLines is antigravityCloak over the lines of agTurnedAway only says
// to reword, or over all of them when only is nil.
func agCloakLines(system string, only []bool) string {
	type match struct {
		from, to int
		as       func(string) string
	}
	var at []match
	for i, re := range agTurnedAwayRes {
		if only != nil && !only[i] {
			continue
		}
		for _, m := range re.Regexp().FindAllStringIndex(system, -1) {
			at = append(at, match{m[0], m[1], agSaidAs[i]})
		}
	}
	slices.SortFunc(at, func(a, b match) int { return a.from - b.from })
	var b strings.Builder
	b.Grow(len(system))
	prev := 0
	for _, m := range at {
		if m.from < prev {
			continue
		}
		b.WriteString(system[prev:m.from])
		b.WriteString(m.as(agInvisibleRe.Regexp().ReplaceAllString(system[m.from:m.to], "")))
		prev = m.to
	}
	b.WriteString(system[prev:])
	return b.String()
}

// antigravityCloakMessages is msgs with each line of agUserTurnedAway in
// the text of a user's turn said as agSaidAs says, and whether any was. The
// model's own turns, tool results and every other line are left as they
// are, and msgs itself is never changed.
func antigravityCloakMessages(msgs []ir.Message) ([]ir.Message, bool) {
	var out []ir.Message
	for i, m := range msgs {
		if m.Role == "assistant" {
			continue
		}
		var parts []ir.Part
		for j, pt := range m.Parts {
			if pt.Kind != ir.Text {
				continue
			}
			t := agCloakLines(pt.Text, agUserTurnedAway)
			if t == pt.Text {
				continue
			}
			if parts == nil {
				parts = slices.Clone(m.Parts)
			}
			parts[j].Text = t
		}
		if parts == nil {
			continue
		}
		if out == nil {
			out = slices.Clone(msgs)
		}
		out[i].Parts = parts
	}
	return out, out != nil
}

// antigravityRefuses is what Antigravity says when it turns such a request
// away, on either shape the refusal arrives in: a 429's body, or the reply's
// own error event, where the Code Assist decoder keeps the message and leaves
// the status and its code out of the event.
func antigravityRefuses(said string) bool {
	return strings.Contains(strings.ToLower(said), "resource has been exhausted")
}

// antigravityTurnedAway says whether what p answered a request with system
// as its system instruction is that refusal (#666): an Antigravity account,
// the system prompt it turns away, and its "Resource has been exhausted"
// words. A 429 that says something else — the plan's own allowance used up
// ("You have exhausted your capacity on this model. Your quota will reset
// after …") — is the quota it says, whatever the system prompt (#1425).
func antigravityTurnedAway(p provider.Provider, system, said string) bool {
	return accountAgent(p) == "antigravity" && antigravityTurnsAway(system) && antigravityRefuses(said)
}

// agForeseeing is how long after Antigravity last turned that system prompt
// away a group still skips it for one, without asking: long enough that a
// conversation doesn't wait on the same refusal turn after turn, short
// enough that a block Google lifts is noticed on the next request after it.
const agForeseeing = 6 * time.Hour

// antigravityForeseen says whether p is an Antigravity account that would
// turn body away: it carries the system prompt Antigravity refuses, and
// Antigravity has refused it within agForeseeing. It holds for exactly the
// requests antigravityTurnedAway would tell as the refusal, and it changes
// nothing about the account.
// What it gives is the hint for that system prompt, or "" when p would be
// asked.
func (s *Server) antigravityForeseen(p provider.Provider, from provider.Protocol, body []byte) string {
	if accountAgent(p) != "antigravity" {
		return ""
	}
	at := s.agTurnedAway.Load()
	if at == 0 || time.Since(time.Unix(0, at)) > agForeseeing {
		return ""
	}
	req, err := parse(from, body)
	if err != nil || !antigravityTurnsAway(req.System) {
		return ""
	}
	return antigravityHint(req.System)
}

// antigravityTurnedAwayHint is what magpie adds to Antigravity's words, after
// " — ", for the agent and the Routing page, which says it apart from them in
// its own language (routing/client.js AG_TURNED_AWAY).
const antigravityTurnedAwayHint = "Antigravity answers this 429 to the system prompt of Claude Code and the Claude Agent SDK (Claude Desktop's chats) whatever quota is left, so it is not a quota and waiting won't help; use another provider for these chats, or put one after Antigravity in a routing group"

// antigravityCodexHint is the hint for Codex's GPT-5 system prompt
// (routing/client.js AG_CODEX): the thread keeps the prompt it began with,
// and a new one on the Antigravity model is sent magpie's own.
const antigravityCodexHint = "Antigravity answers this 429 to Codex's own system prompt for GPT-5 models whatever quota is left, so it is not a quota and waiting won't help; a Codex chat begun on a GPT model keeps that prompt after a model switch or a fork, so start a new chat on this model"

// antigravityHermesHint is the hint for Hermes Agent's persona, today's or
// the earlier one, word for word what the antigravity plugin says
// (HERMES_HINT; routing/client.js AG_HERMES).
const antigravityHermesHint = "Antigravity answers this 429 to Hermes Agent's default persona (\"You are Hermes Agent, …\" in its SOUL.md), the current one and the earlier one alike, whatever quota is left, so it is not a quota and waiting won't help; magpie sends it as \"You're Hermes Agent, …\", which goes through, so start SOUL.md another way, or use another provider for these chats"

// antigravityOpenCodeHint is the hint for OpenCode's prompts (OPENCODE_HINT;
// routing/client.js AG_OPENCODE).
const antigravityOpenCodeHint = "Antigravity answers this 429 to OpenCode's system prompt (\"You are OpenCode, …\") whatever quota is left, so it is not a quota and waiting won't help; magpie sends that line as \"You're OpenCode, …\", which goes through, so use another provider for these chats, or put one after Antigravity in a routing group"

// antigravityCodexCLIHint is the hint for Codex's prompt for a model it has
// none of its own for (CODEX_CLI_HINT; routing/client.js AG_CODEX_CLI).
const antigravityCodexCLIHint = "Antigravity answers this 429 to Codex's prompt for a model it has none of its own for (\"You are a coding agent running in the Codex CLI\") whatever quota is left, so it is not a quota and waiting won't help; magpie sends that line as \"You're …\", which goes through, so use another provider for these chats, or put one after Antigravity in a routing group"

// antigravityPiHint is the hint for pi's default prompt (PI_HINT;
// routing/client.js AG_PI).
const antigravityPiHint = "Antigravity answers this 429 to pi's default system prompt (\"You are a coding assistant running inside pi\") whatever quota is left, so it is not a quota and waiting won't help; magpie sends that line as \"running within pi\", which goes through, so give pi a system prompt of your own (--system-prompt) or use another provider for these chats"

// antigravityRFCHint is the hint for omp's RFC 2119 line, word for word
// what the antigravity plugin says (RFC_HINT; routing/client.js AG_RFC).
const antigravityRFCHint = "Antigravity answers this 429 to the line \"RFC 2119 keywords: MUST, REQUIRED, SHOULD, RECOMMENDED, MAY, OPTIONAL.\" that starts oh-my-pi (omp)'s system prompt, and to any prompt that has it, whatever quota is left, so it is not a quota and waiting won't help; magpie sends that line as \"RFC 2119 key words: …\", which goes through, so this one came from a copy of it that was worded another way"

// antigravityHint is the hint for what Antigravity turned away with system
// as its system instruction.
func antigravityHint(system string) string {
	if antigravityTurnsCodexAway(system) {
		return antigravityCodexHint
	}
	if agSays(system, "you are a coding agent running in the codex cli") {
		return antigravityCodexCLIHint
	}
	if antigravityTurnsHermesAway(system) {
		return antigravityHermesHint
	}
	if agSays(system, "you are opencode") {
		return antigravityOpenCodeHint
	}
	if agSays(system, "a coding assistant running inside pi") {
		return antigravityPiHint
	}
	if antigravityTurnsRFCAway(system) {
		return antigravityRFCHint
	}
	return antigravityTurnedAwayHint
}

// turnedAwayStatus is what the agent is told when nobody is left to answer
// what Antigravity turned away: a request it shouldn't send again as it is.
// Antigravity's own 429 had the Anthropic and OpenAI SDKs — Claude Desktop,
// Claude Code — retry it ten times over, each one turned away the same
// (#1425); they retry 408, 409, 429 and 5xx, and not a 400.
const turnedAwayStatus = http.StatusBadRequest

// turnedAwayErrType is the usage log's ErrType for that refusal, in place of
// the 429 Antigravity's body calls it.
const turnedAwayErrType = "prompt_turned_away"
