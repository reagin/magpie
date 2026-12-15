package gateway

// Show request content: the admin page can show what the last requests
// said — the context window card's text and reply, the Request and
// response of the last 40 calls, and on the Masking page the request as
// sent, the text around each masked value and the values themselves. It
// is off unless the admin turns it on (settings' ShowRequestText): the
// people sending requests through a shared gateway didn't agree to its
// admin reading their prompts. Off, magpie keeps none of it in memory:
// the trace keeps no request's body for its text (keepBody), the
// Recent-calls ring keeps a call's metadata and headers but not its
// bodies (record), a masking record keeps no text (noteMaskedUntil), and
// what was kept before the switch went off goes at the next request or
// read. The request archive is its own switch and does as it did.

import (
	"github.com/yetone/magpie/internal/gateway/picture"
	"github.com/yetone/magpie/internal/settings"
)

// HidesRequestText reports whether Show request content is off: not
// turned on. A settings file that can't be read is unknown, and hides it:
// a privacy switch is never taken for on.
func HidesRequestText() bool {
	s, err := settings.SharedChecked()
	return err != nil || !s.ShowRequestText
}

// dropBodies lets go of every request body the trace keeps for its text,
// and of the pictures they held.
func (t *trace) dropBodies() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, b := range t.bodies {
		picture.LetGo(b.images)
	}
	clear(t.bodies)
	t.bodies = nil
}

// withoutText is c without what its request and reply said.
func withoutText(c Call) Call {
	c.RequestBody, c.ResponseBody = "", ""
	c.RequestTruncated, c.ResponseTruncated = false, false
	c.maskIn = nil
	return c
}

// forgetRingText takes the bodies out of every call in the Recent-calls
// ring; s.mu is held.
func (s *Server) forgetRingText() {
	for i := range s.recent {
		s.recent[i] = withoutText(s.recent[i])
	}
}

// ForgetRequestText releases the request and reply bodies kept in the
// trace and recent calls when the admin turns their display off.
func (s *Server) ForgetRequestText() {
	s.trace.dropBodies()
	s.mu.Lock()
	s.forgetRingText()
	s.mu.Unlock()
}
