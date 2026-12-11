package cloudsign

import (
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Volc is the Authorization header of a POST to host's "/" with query
// and body for service in region, at now, as volc-sdk-golang's
// GetSignRequest makes it with Content-Type (contentType), Host,
// X-Content-Sha256 and X-Date signed, in that (sorted) order; with the
// X-Date and X-Content-Sha256 the request is to send.
func Volc(ak, sk, region, service, host, contentType string, query url.Values, body []byte, now time.Time) (auth, xDate, contentSHA string) {
	xDate = now.UTC().Format("20060102T150405Z")
	date := xDate[:8]
	contentSHA = Hash(body)
	const signed = "content-type;host;x-content-sha256;x-date"
	canonical := strings.Join([]string{
		http.MethodPost,
		"/",
		Query(query),
		"content-type:" + contentType + "\n" +
			"host:" + host + "\n" +
			"x-content-sha256:" + contentSHA + "\n" +
			"x-date:" + xDate + "\n",
		signed,
		contentSHA,
	}, "\n")
	scope := date + "/" + region + "/" + service + "/request"
	toSign := strings.Join([]string{"HMAC-SHA256", xDate, scope, Hash([]byte(canonical))}, "\n")
	key := mac([]byte(sk), date)
	for _, s := range []string{region, service, "request"} {
		key = mac(key, s)
	}
	sig := hex.EncodeToString(mac(key, toSign))
	return "HMAC-SHA256 Credential=" + ak + "/" + scope + ", SignedHeaders=" + signed + ", Signature=" + sig, xDate, contentSHA
}

// Query is a query as Volcengine's SDK signs and sends it: sorted by key,
// percent-encoded, a space as %20 (its normquery).
func Query(v url.Values) string {
	return strings.ReplaceAll(v.Encode(), "+", "%20")
}
