package cloudsign

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"sort"
	"strings"
	"time"
)

// ACS3 is the headers of an ACS3-HMAC-SHA256 request of an RPC action to
// host at path, with no query and body, at now with nonce: as Alibaba's
// own client (acs.ts signAcsRequest) signs it, the signed headers sorted,
// content-type among them.
func ACS3(ak, sk, host, path, action, version string, body []byte, now time.Time, nonce string) map[string]string {
	hashed := Hash(body)
	h := map[string]string{
		"host":                  host,
		"x-acs-action":          action,
		"x-acs-version":         version,
		"x-acs-date":            now.UTC().Format("2006-01-02T15:04:05Z"),
		"x-acs-signature-nonce": nonce,
		"x-acs-content-sha256":  hashed,
		"content-type":          "application/json",
	}
	keys := make([]string, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var ch strings.Builder
	for _, k := range keys {
		ch.WriteString(k + ":" + h[k] + "\n")
	}
	signed := strings.Join(keys, ";")
	canonical := strings.Join([]string{http.MethodPost, path, "", ch.String(), signed, hashed}, "\n")
	toSign := "ACS3-HMAC-SHA256\n" + Hash([]byte(canonical))
	m := hmac.New(sha256.New, []byte(sk))
	m.Write([]byte(toSign))
	h["authorization"] = "ACS3-HMAC-SHA256 Credential=" + ak + ",SignedHeaders=" + signed + ",Signature=" + hex.EncodeToString(m.Sum(nil))
	return h
}

// Nonce is a random x-acs-signature-nonce.
func Nonce() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
