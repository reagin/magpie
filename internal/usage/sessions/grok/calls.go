package grok

import "time"

// CallCarry is what a read of a session's updates carries on with:
// what of its summary the turns are counted under.
type CallCarry struct {
	Since time.Time `json:"since,omitzero"`
	Model string    `json:"model,omitempty"`
	// Asked is the model the session's last prompt was asked on (its
	// user_message_chunk's _meta.modelId), "" before one is read
	Asked string `json:"asked,omitempty"`
}

const GatewayPrefix = "magpie/"
