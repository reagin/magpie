package claude

import (
	"encoding/json"

	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// Claude appends one record per content block, repeating message-level usage.
// Keep the current response until a result, next response or turn boundary;
// count it once, using the last usage record. Transcript timestamps don't
// record request or tool start, so those intervals are explicitly inferred.
type TraceMessage struct {
	Span    store.TraceSpan
	Content []json.RawMessage
	Stop    string
}
