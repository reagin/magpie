package gateway

import "github.com/yetone/magpie/internal/gateway/stepsignals"

// stepsOf reads the turn a request is in, from where it began (turnBegun):
// stepsignals.Read of its messages.
func stepsOf(req *Request, at turnAt) stepsignals.Steps {
	if req == nil {
		return stepsignals.Steps{}
	}
	return stepsignals.Read(req.Messages, at.msg, at.part)
}
