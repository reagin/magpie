package failwords

import (
	"github.com/yetone/magpie/internal/platform/lazyre"
)

// Unanswered are the error Go's client gives a request that had no reply
// at all, as magpie writes it in a 502 (`<provider>: Post "<url>": EOF`):
// the connection closed or reset before a byte of a reply, or wasn't
// made. Two accounts' read word for word alike, the URL being the
// provider's, but say nothing of the request: two ChatGPT accounts'
// "Codex: Post …/backend-api/codex/responses: EOF" were taken for a 5xx
// the request gets (sameRefusal), and a Cindy subagent's turn was told
// the 502 after 1.7s, its last account not asked again after a moment
// as for any other 502 that passes (Zanghaihuase6m on X). The quote may
// come escaped, in the JSON of the error.
var Unanswered = lazyre.New(`\b(?:Post|Get|Put|Patch|Delete|Head) \\?"[a-z][a-z0-9+.-]*://[^"\s]*\\?": `)

// IDRun is a run in an error's words that differs from one try to the
// next: a request or trace id, a timestamp.
var IDRun = lazyre.New(`[0-9a-fA-F][0-9a-fA-F-]{11,}|\d{6,}`)
