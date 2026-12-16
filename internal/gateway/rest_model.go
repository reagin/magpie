package gateway

import (
	"bytes"
	"net/http"
	"strings"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/platform/lazyre"
)

// rateUntilSaid says a refusal read as out of quota until the time it
// names (by "resets") calls itself a rate or frequency limit (rateWords,
// words in a link apart): the app words its rest as rate limited, with
// that time. How long it rests, and what it rests, are a quota's.
func rateUntilSaid(why, by string, body []byte) bool {
	return why == failQuota && by == "resets" && rateWords.Match(urlWords.ReplaceAll(wordsOf(body), nil))
}

// vendorOverloaded says a failure is the vendor's servers too busy for
// the request — a 529 (Anthropic's overloaded_error, the ChatGPT backend's
// server_is_overloaded), or a 5xx whose words say overloaded (Gemini's
// 503 "The model is overloaded") — which any account of it would have
// met alike (saidOverloaded).
func vendorOverloaded(status int, body []byte) bool {
	w := wordsOf(body)
	return saidOverloaded(status, string(w)) || demandRefused(status, w)
}

// demandRefused says a refusal, its words w (wordsOf), is the vendor too
// busy for anyone just now (demanded), under any status but a 401's
// sign-in or a 402's payment.
func demandRefused(status int, w []byte) bool {
	return status >= 400 && status != http.StatusUnauthorized && status != http.StatusPaymentRequired && demanded(w)
}

// demanded says an error's words (wordsOf) are the vendor too busy for
// anyone just now (demandWords), and say nothing of a balance or an
// allowance spent (brokeWords, spentSaidWords). Words in a link don't
// count.
func demanded(w []byte) bool {
	w = urlWords.ReplaceAll(w, nil)
	return demandWords.Match(w) && !brokeWords.Match(w) && !spentSaidWords.Match(w)
}

// restFail is how a try's row words the failure its rest r was for: the
// vendor too busy for the request (vendorOverloaded) says so, as a told
// failure does (toldFail), where r's Why is failOther, rather than "403 ·
// failed".
func restFail(r Rest, status int, body []byte) string {
	if r.Why == failOther && vendorOverloaded(status, body) {
		return failOverloaded
	}
	return r.Why
}

// modelCooledDown is a relay's refusal of one model whose pooled
// credentials cooled down (modelCooling): out of quota, credit or rate,
// the limit is that model's on the relay, and the key's other models are
// still asked (#3039). Its rest, its ladder and its sink are the model's,
// as a remote magpie's are (remoteModelRest).
func modelCooledDown(why string, body []byte) bool {
	return (why == failQuota || why == failCredit || why == failRate) && modelCooling.Match(wordsOf(body))
}

// modelLimited says a refusal for want of quota, credit or rate is the
// model's own, not the key's or account's: a relay's pooled credentials of
// the model cooled down (modelCooledDown), the vendor's words name the
// model it limited (modelNamed), or Antigravity's quota of the model's
// pool is used up (antigravityPoolSpent).
func modelLimited(c candidate, why string, body []byte) bool {
	return modelCooledDown(why, body) || modelNamed(c, why, body) || antigravityPoolSpent(c, why, body)
}

// antigravityPoolQuota is Antigravity's refusal of a model whose quota pool
// is used up, in agy's words ("Individual quota reached. Please upgrade
// your subscription to increase your limits. Resets in 1h18m40s.", or, for
// the Claude and GPT-OSS pool, "Third-party quota reached. Please switch to
// Gemini models or upgrade your subscription to increase your limits.
// Resets in 3h22m19s.", which the agy-cli plugin relays) or Code Assist's
// ("You have exhausted your capacity on this model. Your quota will reset
// after 3h19m30s.").
var antigravityPoolQuota = lazyre.New(`(?i)\b(?:individual|third-party) quota reached\b|\bexhausted your capacity on this model\b`)

// antigravityPoolSpent says a quota refusal is Antigravity's for the
// model's pool, not the account's: Google counts an Antigravity account's
// quota per pool of models (Claude and GPT in one, Gemini's apart), and
// has no allowance of the whole account to run out. It rests the model,
// so the account's other pools are still asked. BruceLu73129013 on X
// (agy-cli 0.1.87): Opus used up rested the account, and Gemini 4 Carbon,
// its quota left, was answered the same 429 from the rest (timedHeld).
// The retired built-in's readings told the pools apart (Pooled); agy-cli's
// windows are display only (aside), so routing has no reading to narrow
// the rest by, and the refusal's own words are what tell it. Only a
// Google sign-in's (googleSignIn): another vendor's "individual quota
// reached" says nothing of pools, and rests what it always did.
//
// A relay that serves an agy-cli account behind a key (an OpenAI-compatible
// provider of its own name, another magpie behind a relay that drops
// magpie's headers) passes the same refusal on in the plugin's own framing,
// "agy bridge: Antigravity quota reached: …" (agyBridgeQuota), or Code
// Assist's "exhausted your capacity on this model". That is the model's
// pool upstream too, not the key's allowance at the relay, so it rests the
// model on that key (mayne_wong on X, magpie 0.1.5515: a relay's "agy
// bridge … out of its allowance" 429 rested the whole key for 115h, and
// every other model on it was answered the kept 429). Antigravity's bare
// words from any other provider still rest what they always did.
func antigravityPoolSpent(c candidate, why string, body []byte) bool {
	if c.model == "" || why != failQuota && why != failRate {
		return false
	}
	words := wordsOf(body)
	if googleSignIn(c.p) {
		return antigravityPoolQuota.Match(words)
	}
	return agyBridgeQuota.Match(words)
}

// agyBridgeQuota is the agy-cli plugin's quota refusal as a relay passes it
// on ("agy bridge: Antigravity quota reached: Individual quota reached. …
// Resets in 115h…"), the agy-tui plugin's ("agy-tui: Antigravity quota
// reached: Third-party quota reached. …", plugins#2093), or Code Assist's,
// which names the model itself.
var agyBridgeQuota = lazyre.New(`(?i)\bagy(?: bridge|-tui): antigravity quota reached: (?:individual|third-party) quota reached\b|\bexhausted your capacity on this model\b`)

// modelLimitedBy is modelLimited, and a Claude account's plain rate limit
// (claudeModelRate) too, which the reply's headers help tell.
func modelLimitedBy(c candidate, why string, header http.Header, body []byte) bool {
	return modelLimited(c, why, body) || claudeModelRate(c, why, header, body)
}

// claudeModelRate says a Claude account's 429 rate_limit_error, which names
// no window, is the limit of the model it was sent for: Anthropic counts
// rate limits per model (kaitokiku on X: Fable rate limited rested the
// account, and Opus showed "限流 · 42 分钟后恢复" with it, though Opus
// answered). A refusal of the account's allowance rests the account: the
// 5-hour, session, weekly or usage words (failQuota, never failRate), or
// anthropic-ratelimit-unified headers whose representative claim is a
// window that counts every model.
func claudeModelRate(c candidate, why string, header http.Header, body []byte) bool {
	if why != failRate || c.model == "" || c.p.Account == nil || c.p.Account.UsageAgent() != "claude" {
		return false
	}
	if claim := strings.ToLower(header.Get("anthropic-ratelimit-unified-representative-claim")); claim != "" {
		switch claim {
		case "five_hour", "seven_day", "overage", "session", "weekly":
			return false
		}
	}
	return !claudeWindowWords.Match(bytes.ToLower(wordsOf(body)))
}

// modelNamed says a rate or quota refusal names c's model in the vendor's
// words, as the vendors that count per model do: OpenAI's "Rate limit
// reached for gpt-4o in organization … on tokens per min", Groq's "Rate
// limit reached for model `llama-3.3-70b-versatile` … on tokens per day",
// Gemini's quota failure with the model in its quotaDimensions (#2120324393599729686,
// WJaunita45604 on X). The limit is that model's, on that key or account:
// its other models are still asked, where the whole key used to rest until
// the one model came back. A refusal that names no model, or another, is the
// key's as before, and so is one for want of credit, a balance every model
// draws on.
func modelNamed(c candidate, why string, body []byte) bool {
	if c.model == "" || why != failRate && why != failQuota {
		return false
	}
	words := bytes.ToLower(wordsOf(body))
	name := strings.ToLower(c.model)
	if namesModel(words, name) || claudeFamilyLimit(c, name, words) {
		return true
	}
	// a name the router prefixed (vendor/model) is said without it
	if i := strings.LastIndexByte(name, '/'); i >= 0 && i < len(name)-1 {
		return namesModel(words, name[i+1:])
	}
	return false
}

// claudeFamilyLimit says a Claude account's refusal is its own limit for
// the family of model, as Claude Code words it: "You've reached your Fable
// limit. Run /usage-credits to continue or switch models with /model"
// (YsiCing on X: Opus was refused with it, its quota left). The family is
// the word between "your" and "limit", found in the model's id. The
// account-wide windows say "usage", "session", "weekly", "5-hour"
// or nothing ("You've hit your limit"), and rest the account.
func claudeFamilyLimit(c candidate, model string, words []byte) bool {
	if c.p.Account == nil || c.p.Account.UsageAgent() != "claude" {
		return false
	}
	m := claudeFamilyWords.FindSubmatch(words)
	if m == nil {
		return false
	}
	switch fam := string(m[1]); fam {
	case "usage", "session", "weekly", "monthly", "daily", "hourly", "rate", "plan", "message", "credit", "credits", "free", "extra", "overage":
		return false
	default:
		return strings.Contains(model, fam)
	}
}

// namesModel says name stands in words as a whole id: not the front of a
// longer one (gpt-4o in gpt-4o-mini), nor the end of one. A full stop or
// colon that ends a sentence still ends the id.
func namesModel(words []byte, name string) bool {
	n := []byte(name)
	if len(n) == 0 {
		return false
	}
	idByte := func(b byte) bool {
		return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '-' || b == '_' || b == '.'
	}
	for from := 0; ; {
		i := fastjson.BodyIndexBytes(words[from:], n)
		if i < 0 {
			return false
		}
		i += from
		end := i + len(n)
		from = i + 1
		if i > 0 && (idByte(words[i-1]) || words[i-1] == ':' && i > 1 && idByte(words[i-2])) {
			continue
		}
		if end < len(words) {
			b := words[end]
			if idByte(b) && !(b == '.' && (end+1 == len(words) || !idByte(words[end+1]))) {
				continue
			}
		}
		return true
	}
}

// remoteModelRest says a refusal for want of quota, credit or rate rests
// only the model it was about, when it came from another computer's magpie
// (a Remote magpie provider, LAN share): that magpie serves each of its
// models from its own providers and rests them itself, so one of them out
// of quota there says nothing of the others (bigsteven on Discord: the
// remote's 429 for one model rested every model on it for the 3 hours it
// named). A restricted account, or one its vendor wants verified first, is
// that computer's account too, on the model it serves there (#1849: the
// restricted one says so in magpie's own words, which no vendor uses, so
// the refusal is read whoever answered). Its key refused, or the computer
// unreachable, still rests it whole, and so does the key's own limit there
// (keyLimited's 429, with remoteKeyLimitHeader), which refuses every model
// alike (#2077). A magpie added by hand, as an OpenAI-compatible provider
// of its own name, is one all the same: its reply names the provider that
// answered there (providerHeader, which keepRetry notes as
// answeredThereHeader), as no vendor's does (lagrangepoint1813
// on Discord: "Remote Magpie: Claude Code: You've hit your session
// limit" answered every model of it for the five hours it named).
func remoteModelRest(c candidate, why string, header http.Header) bool {
	if !c.p.IsRemoteMagpie() && header.Get(answeredThereHeader) == "" || header.Get(remoteKeyLimitHeader) != "" || header.Get(keyLimitThereHeader) != "" {
		return false
	}
	return why == failQuota || why == failCredit || why == failRate || why == failRestricted || why == failVerify
}
