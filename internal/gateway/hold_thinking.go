package gateway

import (
	"net/http"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/replyread"
	"github.com/yetone/magpie/internal/gateway/sseio"
	"github.com/yetone/magpie/internal/provider"
)

// holdLongest is the longest a stream is held waiting for its first
// content, and holdMost the most of it.
const (
	holdLongest = 15 * time.Second
	holdMost    = 1 << 20
)

// holdBuffered is how long a stream is held once the ChatGPT backend has
// said it holds the reply back for extra safety checks (response.metadata,
// safety_buffering): gpt-6.x at xhigh said nothing for 35s and then failed
// with bio_policy, which went to Codex as its "This content can't be
// shown" once 15s had let the stream through (#248). Codex waits 300s for
// a stream's next event.
const holdBuffered = 4 * time.Minute

// holdThinking is how long a stream is held while all it has is reasoning,
// shown to nobody yet: Claude refused Claude Code after 10–25s of thinking,
// which had let the stream through, so Claude Code got the refusal ("…'s
// safeguards stopped the response above") and the next account was never
// asked (#248). A reply that goes on to say something is let through, its
// reasoning with it, as soon as it does.
const holdThinking = 4 * time.Minute

// holdLead is how long a stream with nothing but the frames that come
// before a reply is held, when its agent is kept alive meanwhile
// (keptQuiet): as long as one that only reasons, under the 300s Codex
// waits for its next event. With nothing to keep the agent alive (a
// Gemini stream), it is let through at holdLongest as before.
const holdLead = holdThinking

// keptQuiet says whether the agent of a held stream is kept alive with
// SSE comments while it is held (keepQuiet, keepAlive): it asked for a
// stream, in a protocol that takes a comment.
func (h *holdWriter) keptQuiet() bool {
	return h.streams && h.alive != nil && h.alive.proto != provider.Gemini
}

// refusesAfterThinking tells whether a model's vendor may end a reply that
// has only reasoned with its safety filter's refusal: Claude's stop_reason
// refusal, OpenAI's content_filter or bio_policy, Gemini's SAFETY (#248),
// and DeepSeek's content_filter: deepseek-v4.1-flash on WorkBuddy reasoned
// for 5s and then ended content_filter with nothing said (the plugin takes
// out the filter's canned line), and with its reasoning let through the
// group's next member was never asked and DeepSeek Harness failed "The
// model refused to complete the request" (itspig, plugins #540).
// Anybody else's reasoning — GLM's, Kimi's… — is shown as it comes: held,
// GLM on a ZCode account through a group showed Claude Code its thinking
// only once the text began, all at once (悠悠哥 on Discord).
func refusesAfterThinking(model string) bool {
	if modelFamily(model) != "" {
		return true
	}
	return geminiAfterThinking(model) || deepseekAfterThinking(model)
}

// geminiAfterThinking tells whether the model is Gemini's. Like DeepSeek
// (#4512), a native Gemini /v1beta stream cannot hand over a refusal after
// its thinking in the same stream (handsOver), so once a Gemini member has
// gone on from its thinking to an answer thoughtCleanMost times running, its
// reasoning streams through as it comes (#9579).
func geminiAfterThinking(model string) bool {
	m := strings.ToLower(model)
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	return strings.HasPrefix(m, "gemini")
}

// deepseekAfterThinking tells whether the model is DeepSeek's, a vendor
// whose reasoning the refusal hold lets go once the member has gone on from
// its thinking to an answer enough times running (holdsThinking) whether or
// not a refusal after it can be handed over (#4512).
func deepseekAfterThinking(model string) bool {
	m := strings.ToLower(model)
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	return strings.HasPrefix(m, "deepseek")
}

// thoughtCleanMost is how many thinking replies in a row that went on to
// an answer trust a member with its reasoning as it comes
// (holdsThinking): DeepSeek's filter refuses after thinking hardly ever (#4512:
// one content_filter in 33,245 group requests over 7 days), and held,
// every one of those requests kept the agent waiting its whole thinking
// out. A refusal of its own takes the trust back (thoughtRefused).
const thoughtCleanMost = 3

// holdsThinking tells whether the try's reasoning is held back for a
// refusal after it while another candidate could answer. DeepSeek's and
// Gemini's (#9579) are held until the member's thinking has gone on to an
// answer thoughtCleanMost times running; past that they go through as they
// come, GLM's way. Claude's and GPT's are trusted the same way only where a
// refusal after them is handed to the next candidate in the same stream
// (handsOver, refusalHandover), and are held whatever the member answered
// lately where it isn't (#248): told to the agent, such a refusal would
// end the turn with nothing said (#4166).
func (s *Server) holdsThinking(c candidate, handsOver bool) bool {
	if !refusesAfterThinking(c.model) {
		return false
	}
	if !deepseekAfterThinking(c.model) && !geminiAfterThinking(c.model) && !handsOver {
		return true
	}
	s.thoughtMu.Lock()
	defer s.thoughtMu.Unlock()
	return s.thoughtClean[c.p.ID+"/"+c.model] < thoughtCleanMost
}

// thoughtAnswered counts a thinking reply that went on to an answer, for
// holdsThinking's trust to run out on.
func (s *Server) thoughtAnswered(c candidate) {
	if !refusesAfterThinking(c.model) {
		return
	}
	s.thoughtMu.Lock()
	defer s.thoughtMu.Unlock()
	if s.thoughtClean == nil {
		s.thoughtClean = make(map[string]int)
	}
	s.thoughtClean[c.p.ID+"/"+c.model]++
}

// thoughtRefused takes the trust back: the member's filter refused a
// reply after (or beside) its thinking (plugins #540), so its reasoning
// is held again for the next requests, until it has answered
// thoughtCleanMost times running.
func (s *Server) thoughtRefused(c candidate) {
	if !refusesAfterThinking(c.model) {
		return
	}
	s.thoughtMu.Lock()
	defer s.thoughtMu.Unlock()
	if s.thoughtClean == nil {
		s.thoughtClean = make(map[string]int)
	}
	s.thoughtClean[c.p.ID+"/"+c.model] = 0
}

// scan reads the held stream's events so far: an error before any content
// fails it; content, or waiting too long for it, lets it through.
func (h *holdWriter) scan() {
	for {
		rest := h.held.Bytes()[h.scanned:]
		end := sseio.EventEnd(rest)
		if end < 0 {
			break
		}
		h.scanned += end
		if h.review && !h.reviewCalls && callBegins(rest[:end]) {
			// a tool call, which streamEvent can take for the reply's
			// lead: no answer to review, and the rest goes as it comes
			h.review, h.wantWhole = false, false
			h.spoke = true
			h.flow()
			return
		}
		switch kind, status, msg := streamEvent(rest[:end]); kind {
		case replyread.EventLead:
			continue
		case replyread.EventBlank:
			h.spoke = true
			continue
		case replyread.EventBuffering:
			h.buffered = true
			continue
		case replyread.EventThinking:
			if h.thinkingShown && !h.wantWhole {
				h.thoughtThrough = h.hold
				h.flow()
				return
			}
			h.thinking = true
			continue
		case replyread.EventError, replyread.EventRefusalError:
			h.failure, h.failMsg = status, msg
			h.refused = kind == replyread.EventRefusalError
			if h.stop != nil {
				h.stop()
			}
			return
		case replyread.EventRefusal:
			// A refusal's stop marker can still have usage and the
			// protocol's terminator after it; an error above cannot.
			h.failure, h.failMsg, h.refused = status, msg, true
			return
		case replyread.EventEmptyEnd:
			if h.emptyFails && !h.spoke && !h.thinking {
				// nothing said, not even reasoning, and the reply over:
				// its usage and terminator may follow, which nobody gets
				h.failure, h.failMsg = http.StatusBadGateway, replyread.EmptyEnded
				if h.stop != nil {
					h.stop()
				}
				return
			}
		}
		h.spoke = true
		if h.wantWhole {
			if why, ok := replyread.EndedIncomplete(rest[:end]); ok && !h.review {
				h.failure, h.failMsg = http.StatusBadGateway, why
				return
			}
			continue // content, held with the rest (whole)
		}
		h.flow()
		return
	}
	if h.wantWhole {
		return
	}
	if h.alive.tooQuiet(0) {
		// Codex has gone as long as it waits for an event: what is held
		// goes now, or it hangs up (agentQuietMost)
		h.flow()
		return
	}
	longest := holdLongest
	if h.buffered {
		longest = holdBuffered
	}
	if h.thinking {
		longest = max(longest, holdThinking)
	}
	if h.keptQuiet() {
		// a stream of nothing but its frames — response.created, pings,
		// an empty message begun — while its agent is kept alive with
		// comments: let through at 15s, the 200 the agent then had made
		// the vendor's server_is_overloaded 21s later the agent's error,
		// with the group's next member never asked (#1418)
		longest = max(longest, holdLead)
	}
	// a group that asks the next member when one is slow to start holds
	// the stream until then, for nothing of it to have reached the agent
	waiting := h.firstWait > 0 && h.first.first == 0
	if waiting {
		longest = max(longest, h.firstWait+time.Second)
	}
	if h.held.Len() > holdMost || time.Since(h.since) > longest {
		h.flow()
		return
	}
	if (h.thinking || h.buffered || waiting || h.keptQuiet()) && (time.Since(h.since) >= h.heldAfter() || h.alive != nil && h.alive.sent) {
		h.keepAlive()
	}
}
