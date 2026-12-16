package settings

// WorkingWindow is the context window Codex and Claude Code are told for a
// model with a larger one, unless FullContext: Codex's own for OpenAI's
// models that can take more.
const WorkingWindow = 272000

// Capped is a model's window n under ContextCap: no longer than it, and
// as it was when the cap is off, is longer than n, or n is not known (0).
func (s Settings) Capped(n int) int {
	if s.ContextCap > 0 && n > s.ContextCap {
		return s.ContextCap
	}
	return n
}

// CappedOwn is a window n the user set themselves under ContextCap: as it
// was unless ContextCapAll, then no longer than the cap.
func (s Settings) CappedOwn(n int) int {
	if s.ContextCapAll {
		return s.Capped(n)
	}
	return n
}

// Working is the context window an agent is told for a model with one of
// n tokens (see FullContext).
func (s Settings) Working(n int) int {
	if w := s.Compact(); w > 0 && n > w {
		return w
	}
	return n
}

// AgentCompact is one agent's Long conversations: Full its FullContext,
// At its CompactAt (0 is WorkingWindow).
type AgentCompact struct {
	At   int  `json:"at,omitempty"`
	Full bool `json:"full,omitempty"`
}

// CompactAgents are the agents whose configs magpie writes a compaction
// window into, by the key each reads: Codex's model catalog
// (auto_compact_token_limit), Claude Code's settings.json
// (CLAUDE_CODE_AUTO_COMPACT_WINDOW, autoCompactWindow) and Grok Build's
// model tables (auto_compact_threshold_percent of the model's window).
// Only these take an AgentCompact.
var CompactAgents = []string{"codex", "claude", "grok"}

// CompactPctAgents are the agents that take a percent of their window to
// compact at (AgentCompactPcts), each by a knob of its own read from its
// source: Claude Code's CLAUDE_AUTOCOMPACT_PCT_OVERRIDE (a percent of its
// auto-compact window, never past the window less 13K), Codex's
// auto_compact_token_limit (tokens, so the percent of the window it is
// given), Grok Build's auto_compact_threshold_percent and Qwen Code's
// context.autoCompactThreshold (a fraction of the window).
var CompactPctAgents = []string{"codex", "claude", "grok", "qwen"}

// CompactPercent is the percent of its window the agent of that kind
// compacts at (AgentCompactPcts), 0 for its own default.
func (s Settings) CompactPercent(kind string) int {
	if p := s.AgentCompactPcts[kind]; p > 0 && p <= 100 {
		return p
	}
	return 0
}

// AtPercent is n tokens at p percent, rounded down so the agent never
// compacts later than p, and n as it is for p of 0 (the agent's default)
// or 100.
func AtPercent(n, p int) int {
	if p <= 0 || p >= 100 || n <= 0 {
		return n
	}
	return max(1, n*p/100)
}

// ForAgent is s as the agent of that kind reads Long conversations: its
// own AgentCompact in CompactAt and FullContext, when it has one.
//
// Grok Build with none of its own, under magpie's default for every agent
// (no size typed, so WorkingWindow), runs to the whole window, where Grok
// Build compacts at a percent of its own (GrokOwnCompact). WorkingWindow
// is Codex's, what OpenAI tells it for its own models; written into Grok
// Build as a percent it compacted a 1M model at 27% and a 512K one at 53%
// (@taktoshilite on X). A size the user typed, for every agent or for
// Grok Build, still holds. Kigi, a fork of Grok Build, compacts at the
// same 85% of its own and is told the same way.
func (s Settings) ForAgent(kind string) Settings {
	if c, ok := s.AgentCompacts[kind]; ok {
		s.CompactAt, s.FullContext = c.At, c.Full
	} else if (kind == "grok" || kind == "kigi") && s.CompactAt == 0 {
		s.FullContext = true
	}
	return s
}

// GrokOwnCompact says Grok Build runs to the whole window only because it
// has no Long conversations of its own and every agent's is magpie's
// default (ForAgent): it compacts where Grok Build itself does, 85% of the
// window unless the user's [session] says otherwise (grok-build's
// DEFAULT_AUTO_COMPACT_THRESHOLD_PERCENT; xAI's own models come with 80).
func (s Settings) GrokOwnCompact() bool {
	_, own := s.AgentCompacts["grok"]
	return !own && s.CompactAt == 0 && !s.FullContext
}

// FullWindowChosen says the user turned Full window on for the agent whose
// lists go by kind (Agent.ListsFor): its own Long conversations, else the
// one for every agent. Only the agents Full window speaks to count: Codex,
// Claude Code and Claude Desktop's Code tab, which runs Claude Code under
// Claude Code's, Grok Build and Kigi. Grok Build and Kigi running to the
// whole window by magpie's default (ForAgent) is not the user's choice.
func (s Settings) FullWindowChosen(kind string) bool {
	switch kind {
	case "claude-desktop":
		kind = "claude"
	case "codex", "claude", "grok", "kigi":
	default:
		return false
	}
	if c, own := s.AgentCompacts[kind]; own {
		return c.Full
	}
	return s.FullContext
}

// Compact is where a conversation on a longer window is compacted when
// neither its model nor its provider says (ModelCompacts): CompactAt,
// else WorkingWindow, and 0 under FullContext, the model's whole window.
func (s Settings) Compact() int {
	if s.FullContext {
		return 0
	}
	if s.CompactAt > 0 {
		return s.CompactAt
	}
	return WorkingWindow
}
