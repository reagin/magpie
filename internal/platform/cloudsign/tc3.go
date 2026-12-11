package cloudsign

import (
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// TC3 is the Authorization header of a POST to host's "/" with payload
// for action, at ts, as Tencent Cloud's TC3-HMAC-SHA256 makes it with
// Content-Type (contentType), Host and X-TC-Action signed.
func TC3(secretID, secretKey, service, host, action, contentType string, payload []byte, ts time.Time) string {
	date := ts.UTC().Format("2006-01-02")
	const signed = "content-type;host;x-tc-action"
	canonical := strings.Join([]string{
		http.MethodPost,
		"/",
		"",
		"content-type:" + contentType + "\n" +
			"host:" + host + "\n" +
			"x-tc-action:" + strings.ToLower(action) + "\n",
		signed,
		Hash(payload),
	}, "\n")
	scope := date + "/" + service + "/tc3_request"
	toSign := strings.Join([]string{"TC3-HMAC-SHA256", strconv.FormatInt(ts.Unix(), 10), scope, Hash([]byte(canonical))}, "\n")
	key := mac([]byte("TC3"+secretKey), date)
	key = mac(key, service)
	key = mac(key, "tc3_request")
	sig := hex.EncodeToString(mac(key, toSign))
	return "TC3-HMAC-SHA256 Credential=" + secretID + "/" + scope + ", SignedHeaders=" + signed + ", Signature=" + sig
}
