package provider

// Why a ChatGPT account's usage read failed, in words the account's row
// can say (hmy on Discord: five ChatGPT accounts in use, each saying only
// "Allowance unavailable"). The read's error used to be Go's: the bare
// status text ("Forbidden", "Unauthorized"), a JSON decode error, or a
// transport error naming the URL. The GUI read none of them, so the card
// said nothing it could act on, and why was in a tooltip at best.
//
// The words keep what the old ones were matched for: the status text
// (passing in quota_last.go, keeping the last reading over a 429 or a
// 5xx), a transport error's own words ("timeout", "connection refused"),
// and the vendor's answer itself (codexExpired, codexRevoked), which
// errors.As still finds through Unwrap.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/yetone/magpie/internal/provider/codex"
)

// codexUsageWords is err, a failed /wham/usage read, with words that say
// why. A read held back (allowances read only when asked) is left as it
// is: it isn't a failure, and readDeferred knows its words.
func codexUsageWords(err error) error {
	if err == nil || errors.Is(err, errNotAsked) || strings.Contains(err.Error(), errNotAsked.Error()) {
		return err
	}
	var se *accountStatusError
	var ue *url.Error
	var syn *json.SyntaxError
	var te *json.UnmarshalTypeError
	switch {
	case errors.As(err, &se):
		return &codex.UsageFailed{Err: err, Words: codexStatusWords(se)}
	case errors.As(err, &ue):
		return &codex.UsageFailed{Err: err, Words: "couldn't reach chatgpt.com for the usage read: " + ue.Err.Error()}
	case errors.As(err, &syn), errors.As(err, &te):
		return &codex.UsageFailed{Err: err, Words: "ChatGPT's usage reply isn't one magpie reads: " + err.Error()}
	}
	return err
}

// codexStatusWords says what a non-2xx /wham/usage answer was: always
// with its status as "HTTP <code> <text>", and the backend's own words
// when it gave some. A 401 that says the token expired or the sign-in
// is gone is renewed or marked by codexWindowsRenewing; any other is
// unknown (TestCodexUsageOtherFailuresMarkNobody), so it is told as it
// was, never as a sign-in to make again.
func codexStatusWords(se *accountStatusError) string {
	status := strings.TrimSpace(fmt.Sprintf("HTTP %d %s", se.status, http.StatusText(se.status)))
	if codex.CloudflareChallenge(se.body) {
		// Cloudflare's "Just a moment..." page, sent in place of the
		// backend's answer to a client it wants a browser check of
		return "ChatGPT's Cloudflare check turned the usage read away (" + status + "): chatgpt.com wants a browser check from this network; a proxy or VPN address is the usual cause"
	}
	said := codex.Said(se.body)
	if said != "" {
		said = ": " + said
	}
	return "ChatGPT answered the usage read with " + status + said
}
