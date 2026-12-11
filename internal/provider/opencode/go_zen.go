package opencode

import "net/http"

// ZenPublicRefusal is an answer from Zen's free tier that turns the key
// away as a key: 401, 402 (no balance on it) or 403.
func ZenPublicRefusal(status int) bool {
	return status == http.StatusUnauthorized || status == http.StatusPaymentRequired || status == http.StatusForbidden
}
