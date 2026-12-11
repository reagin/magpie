package backend

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"
)

// Tool is a tool as a subscription's own client is told of it, in MCP's
// shape: the request's tools, which the client calls back through magpie.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// RandomToken is 48 random hex digits, for the secrets and ids a
// backend's run needs; the time's nanoseconds should the system's random
// source fail.
func RandomToken() string {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}
