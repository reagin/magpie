package catalog

import (
	"strconv"
	"strings"
)

// window is the tokens a prompt to m may hold: the input limit where
// models.dev gives one (gpt-5's 272K of its 400K), else the whole context.
// A row whose input limit sits above its window (Cloudflare AI Gateway's
// gpt-5 at 272K over 128K) holds the window: the cap never exceeds it.
//
// Either limit under LeastWindow says nothing (Window), so the other one
// answers, or none does.
func (m mdModel) window() int {
	in, ctx := Window(m.Limit.Input), Window(m.Limit.Context)
	if in > 0 {
		if ctx > 0 && ctx < in {
			return ctx
		}
		return in
	}
	return ctx
}

// LeastWindow is the smallest context window a list is taken at its word
// for. Less can't hold an agent's system prompt, let alone a turn, and an
// agent told it compacts at once or won't send at all (H20 on Discord: hy3
// and Cline's free models listed at 512, which Claude Code and Codex took
// as the model's window). The smallest real chat models' windows are
// about 4096 (gpt-3.5-turbo-instruct's 4095, mythomax's 4096): those stand.
const LeastWindow = 2048

// Window is n as a model's context window: n, or 0 — not known, for
// models.dev, a family's window or the agent's default to answer — when n
// is under LeastWindow.
func Window(n int) int {
	if n < LeastWindow {
		return 0
	}
	return n
}

// ContextOf is the context window models.dev gives a model of this id, as
// most of the providers it lists serving it do, or 0 when it doesn't know
// the model. Like SeesImages it reaches a vendor models.dev doesn't list: a
// proxy serving "openai/gpt-5.4", or "gpt-5.4(high)" with the reasoning
// level CLIProxyAPI takes in the id, which a static model list would
// otherwise leave at the agent's default.
//
// A relay's rename of a model it knows (renamed) that names its window
// ("[1M]", "[200K]", Claude Code's "[1m]") has the window it names: what
// the relay serves it at, as Claude Code takes claude-opus-5[1m] for 1M.
//
// Last, a model it lists under another spelling (normalFor): Volcengine
// Ark's kimi-k3-1-pro-261024 has kimi-k3.1-pro's window. A window the
// vendor's own list gives is read before this, by the caller, and stays.
func ContextOf(id string) int { return contextAs(id, true) }

// WholeOf is the context window, prompt and reply together, that
// models.dev gives model id beside an input limit of window: 1050000 for
// gpt-6.2-sol told 922000, the input limit Context holds (window). 0 when
// none of its entries pairs that input limit with a larger context: a
// window the user typed, or one a vendor's own list gives, is a window of
// its own, and an agent that takes both (OpenCode's limit.context and
// limit.input) is told it alone, as before. The id is looked up as
// ContextOf looks it up: a relay's spelling or a snapshot of it.
func WholeOf(id string, window int) int {
	if window <= 0 {
		return 0
	}
	load()
	return wholeIn(bareID(id), window, true)
}

func wholeIn(b string, window int, spellings bool) int {
	if w, ok := found(b, wholes); ok {
		return w[window]
	}
	if !spellings {
		return 0
	}
	if r, _, ok := renamed(b); ok {
		if w := wholeIn(r, window, false); w > 0 {
			return w
		}
	}
	if n, ok := normalFor(b); ok {
		return wholeIn(n, window, false)
	}
	if t, ok := untagged(b); ok {
		return wholeIn(t, window, true)
	}
	return 0
}

// contextAs is ContextOf, with another spelling (normalFor), the model
// the user said it is the same as (UserSame) and a tag in brackets taken
// off (untagged) only when spellings is true.
func contextAs(id string, spellings bool) int {
	load()
	return contextIn(bareID(id), spellings, spellings)
}

// contextIn is contextAs for a bare id, the user's word (UserSame) heard
// only with user: the model it names is looked up as any other, but not
// sent to the user's word again.
func contextIn(b string, spellings, user bool) int {
	if w, ok := found(b, windows); ok {
		return w
	}
	if s, ok := userSame(b, user); ok {
		if w := contextIn(s, true, false); w > 0 {
			return w
		}
	}
	if r, w, ok := renamed(b); ok {
		if w > 0 {
			return w
		}
		if w, ok := found(r, windows); ok {
			return w
		}
	}
	if n, ok := normalFor(b); spellings && ok {
		w, _ := found(n, windows)
		return w
	}
	if t, ok := untagged(b); spellings && ok {
		return contextIn(t, true, user)
	}
	if spellings {
		return geminiKinWindow(b)
	}
	return 0
}

// geminiKinWindow is the window a Gemini model models.dev doesn't list
// yet takes: the one every Gemini of its generation it does list agrees
// on, or 0. models.dev lags a new Gemini by a day or more, while Google's
// lists name it at once; Gemini 4 Carbon came after Argon and read no
// window (stockAAAAA on X), where Google's model page gives both 1M.
// Siblings that differ give no guess.
func geminiKinWindow(b string) int {
	rest, ok := strings.CutPrefix(b, "gemini-")
	if !ok {
		return 0
	}
	i := 0
	for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
		i++
	}
	// a whole generation then a name (gemini-4-carbon); gemini-3.8-flash,
	// a point release, is not guessed from the 3.x before it
	if i == 0 || i+1 >= len(rest) || rest[i] != '-' {
		return 0
	}
	prefix := "gemini-" + rest[:i+1]
	w := 0
	for id, n := range windows {
		if !strings.HasPrefix(id, prefix) || n <= 0 {
			continue
		}
		if w != 0 && w != n {
			return 0
		}
		w = n
	}
	return w
}

// OutputOf is the most tokens a reply from a model of this id may hold, as
// most of the providers serving it give it, or 0 when not known.
func OutputOf(id string) int {
	load()
	o, _ := lookup(id, outputs)
	return o
}

// NameWindow is the context window a model's name says it has, for a local
// or custom model nothing else says a window of (maohy915 on X: a
// "Qwen-3.8-27b-128k" he made himself): a last part of the id that is a
// number and a unit alone, set apart by "-", "_" or " " from what comes
// before it (or the last of an Ollama tag, "qwen:27b-128k"). k is 4 to 2048 thousand, m is 1, 2, 4, 5, 8 or 10 million, read
// as the same 1,000 and 1,000,000 a "[200k]" mark is (a name that rounds up
// never promises more than the model takes). Anything else is no window: a
// model's size (27b, pythia-14m, smollm-135m), its version, a date
// (gpt-4o-2024), a quant (q4_k_m), a lone "128k" with nothing before it.
// It is the last resort: the user's own, the server's and models.dev's
// windows are read before it.
func NameWindow(id string) int {
	id = strings.ToLower(strings.TrimSpace(id))
	if i := strings.LastIndexByte(id, '/'); i >= 0 {
		id = id[i+1:]
	}
	// Ollama's "name:tag": the window is in the tag's last part
	// ("qwen:27b-128k"), or in the name's when the tag is latest or only a
	// size ("qwen3-128k:latest", "qwen3-128k:8b")
	if name, tag, ok := strings.Cut(id, ":"); ok {
		if n := nameWindow(tag); n > 0 {
			return n
		}
		if tag == "latest" || strings.HasSuffix(tag, "b") && strings.Trim(tag[:len(tag)-1], "0123456789.") == "" {
			return nameWindow(name)
		}
		return 0
	}
	return nameWindow(id)
}

// nameWindow is NameWindow of an id with no tag.
func nameWindow(id string) int {
	i := strings.LastIndexAny(id, "-_ ")
	if i <= 0 || i+1 >= len(id) {
		return 0
	}
	tail := id[i+1:]
	unit := tail[len(tail)-1]
	if unit != 'k' && unit != 'm' {
		return 0
	}
	num := tail[:len(tail)-1]
	if num == "" || len(num) > 4 || num[0] == '0' || strings.Trim(num, "0123456789") != "" {
		return 0
	}
	n, _ := strconv.Atoi(num)
	switch {
	case unit == 'k' && n >= 4 && n <= 2048:
		return n * 1_000
	case unit == 'm' && (n == 1 || n == 2 || n == 4 || n == 5 || n == 8 || n == 10):
		return n * 1_000_000
	}
	return 0
}
