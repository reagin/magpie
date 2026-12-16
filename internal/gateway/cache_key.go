package gateway

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/provider"
)

// cacheKeyField is the client's prompt cache key as a request carries it
// upstream; a provider that refused it is remembered under it in unfit.
const cacheKeyField = "prompt_cache_key"

// ownCacheKey says a request translated for p goes with a prompt cache
// key for its conversation when the client sent none (an Anthropic
// client's never has one): OpenAI's API routes a conversation by it to
// where its prompt is cached, and a relay in front of it can refuse a
// request without it ("prompt_cache_key is required", CyberCaius's
// AnyRouter on Discord). Only OpenAI's own API with a key, Mistral's
// (its prompt_cache_key keeps a conversation on the server that holds its
// cache; daoche_wuzui on X), and a provider
// the user added by its address, which may be such a relay: a vendor's
// preset, a signed-in account (the ChatGPT backend gets its own, as Codex
// CLI sends it), a plugin, Bedrock and Vertex are sent nothing they didn't
// get before, nor is a provider whose extraBody names the field: the
// user's value is the one sent. One whose 400 names the field is asked again without it and
// not sent it again (forwardTranslated); another 400 is not retried for
// it.
func ownCacheKey(p provider.Provider) bool {
	if p.Account != nil || p.IsPlugin() || p.IsBedrock() || p.IsVertex() {
		return false
	}
	if _, ok := p.ExtraBody[cacheKeyField]; ok {
		return false // the user's own extraBody key (#1604) is theirs to fill
	}
	if _, ok := p.ExtraBody["!"+cacheKeyField]; ok {
		return false
	}
	if p.AddedByAddress() || isMistral(p) {
		return true
	}
	h := p.VendorHost()
	return h == "api.openai.com" || strings.HasSuffix(h, ".api.openai.com")
}

func isMistral(p provider.Provider) bool {
	return p.Preset == "mistral" || p.Host() == "api.mistral.ai"
}

// mistralAffinityHeader is the header Mistral routes a conversation's
// requests by, to the server that holds its KV cache. Mistral's own Vibe
// sends it every turn (its CHANGELOG: "KV cache warming via x-affinity";
// vibe/_runtime_config.py request_headers), and pi-ai's
// buildMistralHeaders sets it from the session id unless the model's or
// the call's headers name one (daoche_wuzui on X).
const mistralAffinityHeader = "x-affinity"

// mistralAffinity is the x-affinity a request to Mistral's API goes with:
// the client's own, as it sent it, else a hash of its session or
// conversation, never the id itself, the same for every turn of it. Empty
// for any other vendor, and for a request with no conversation to name.
// The user's own headers for the provider are put on after it.
func mistralAffinity(p provider.Provider, in http.Header, session string) string {
	if !isMistral(p) || p.Account != nil || p.IsPlugin() {
		return ""
	}
	if v := strings.TrimSpace(in.Get(mistralAffinityHeader)); v != "" {
		return v[:min(len(v), 128)]
	}
	if session == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("mistral-affinity\x00" + session))
	return hex.EncodeToString(sum[:16])
}

// withMistralCacheKey gives a Chat or Responses body bound for Mistral the
// prompt_cache_key Mistral routes a conversation by to where its prompt is
// cached (daoche_wuzui on X: poor cache hits). The key is a hash of the
// session or conversation, never the id itself, and a key the client sent,
// or the user's extraBody, is the one kept. A body with no conversation to
// name gets none.
func withMistralCacheKey(p provider.Provider, in http.Header, body []byte) []byte {
	if !isMistral(p) || !ownCacheKey(p) || fastjson.TopGet(body, cacheKeyField).Exists() {
		return body
	}
	id := cmp.Or(sessionOf(in), conversationID(in, body))
	if id == "" {
		return body
	}
	sum := sha256.Sum256([]byte("mistral\x00" + id))
	// written in ahead of the first member, so the client's own bytes
	// (and the order its messages were sent in, for the cache) stay as sent
	i := bytes.IndexByte(body, '{')
	if i < 0 || len(bytes.TrimSpace(body[:i])) > 0 {
		return body
	}
	rest := bytes.TrimLeft(body[i+1:], " \t\r\n")
	sep := ","
	if len(rest) == 0 || rest[0] == '}' {
		sep = ""
	}
	out := make([]byte, 0, len(body)+96)
	out = append(out, body[:i+1]...)
	out = append(out, `"`+cacheKeyField+`":"`+hex.EncodeToString(sum[:])+`"`+sep...)
	return append(out, body[i+1:]...)
}

// cacheKeyOf is the prompt cache key of the conversation req is a turn
// of: the session the client names (sessionOf), else its first user
// message, which every later turn repeats, hashed into a UUID's shape, so
// it is the same for every turn and names nothing of the client, the
// user or magpie.
func cacheKeyOf(in http.Header, req *Request) string {
	h := sha256.New()
	if v := sessionOf(in); v != "" {
		io.WriteString(h, "session\x00"+v)
	} else {
		io.WriteString(h, "first\x00")
		for _, m := range req.Messages {
			if m.Role != "user" {
				continue
			}
			for _, pt := range m.Parts {
				fmt.Fprintf(h, "%v\x00%s\x00%s\x00%s\x00%s\x00", pt.Kind, pt.Text, pt.MediaType, pt.Data, pt.URL)
			}
			break
		}
	}
	x := hex.EncodeToString(h.Sum(nil)[:16])
	return x[:8] + "-" + x[8:12] + "-" + x[12:16] + "-" + x[16:20] + "-" + x[20:]
}
