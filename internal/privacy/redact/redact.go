// Package redact keeps secrets on the machine. What the gateway sends a
// vendor has its secrets (API keys, private keys, tokens, passwords in
// connection strings and assignments), and when asked personal data and the
// user's own words, swapped for placeholders like {{API_KEY_k3v9x2mq}}; what
// the vendor says back has them swapped back, streams included, so the agent
// and the user see the real thing while the vendor never does.
//
// A placeholder is the same for the same value every time (a keyed hash of
// it), so a conversation's history reads the same turn after turn — what a
// vendor cached of it stays good, and a thinking block's signature still
// matches the text it was made for — and one placeholder is never two
// values. The values are held in memory only, by placeholder, as requests
// bring them; a restart loses nothing, since the next request brings them
// again. A value once masked is masked wherever a request has it, whatever
// words are around it (known.go): the vendor writes about a placeholder in
// words no rule knows, and the agent sends that text back with the value.
package redact

import (
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/yetone/magpie/internal/platform/lazyre"
)

// Options says what to mask.
type Options struct {
	Secrets  bool     // API keys, private keys, tokens, passwords
	Personal bool     // emails, phone numbers, ID and bank card numbers
	Words    []string // the user's own: names, codenames, hosts
	// WordsAnyCase matches Words in any case: Nightjar masks NIGHTJAR and
	// nightjar too. Off, a word is matched as written.
	WordsAnyCase bool
	// WordsWhole matches Words only as whole words (acmilan_ on Discord):
	// ABC masks "ABC IS" and 'ABC' but not XABCD, and 123456 masks no part
	// of 91234567, 0.123456 or 123456.78 (wholeWord). Off, a word is found
	// anywhere, inside a longer one too.
	WordsWhole bool
	Rules      []Rule // the user's own rules, masked with the secrets
	// Kinds turns each of the Categories of personal data on or off by its
	// id, where the user chose; one not in it is as its Category.On says.
	// None of them is masked while Personal is off.
	Kinds map[string]bool
	// Model, where set, finds more in the texts to mask (model.go)
	Model Model
	// ModelGeneration is which build of Model this is: a plugin's model
	// whose files or launcher changed (pii.Model's Generation) finds
	// afresh what the old one found in a text sent before (sentSpans)
	ModelGeneration string
	// Route names where a request masked for a vendor may go (the gateway
	// sets it: the providers a model, its fallbacks or a routing group's
	// members are served by). A text sent on it before goes on it again
	// as it went (sentSpans); on another route it is masked afresh.
	Route string
	// MinScore is the score the user has Model's finds need (Settings →
	// Privacy's slider), which Model's own finds are held to already. A
	// value only the model found, masked before at a lower score, isn't
	// masked again as known under it (knownSpans).
	MinScore float64
	// NamesByModel says Model finds Chinese names itself (AstrLink
	// Guard): beside it only a nickname (小王, 老李) is found by the
	// words around it (zhNameSpans)
	NamesByModel bool
	// Shape sends a key as a made-up key of its form, not a placeholder
	// (shape.go)
	Shape bool

	// Actions is what is done with a value of a kind (a Hit's Kind) other
	// than masking it, where the user chose: Warn sends it as written,
	// Block masks it and the request is held back (the gateway's). A kind
	// not in it is masked.
	Actions map[string]string
	// Allow are values the user lets go as written, whichever finder finds
	// them: each a whole value, in any case.
	Allow []string

	// Seen, where set, is told of each value masked, warned of or blocked
	Seen func(Hit)

	// found are the spans Model found, by text, for one request's texts
	found map[string][]Found
	// args is masking a tool call's arguments (MaskJSON): the model's
	// one-word name there is never taken for an app's (thingNamed)
	args bool
	// sent is masking for a vendor (Mask, MaskJSON): a text masked
	// before on Route has the model's finds and the known values it had
	// then (sentSpans)
	sent bool
}

// covers says o masks what a rule of category cat finds: "" are the
// secrets, catPersonal the personal data always masked with it, any other
// one of the Categories.
func (o Options) covers(cat string) bool {
	switch cat {
	case "":
		return o.Secrets
	case catPersonal:
		return o.Personal
	}
	if !o.Personal {
		return false
	}
	if on, ok := o.Kinds[cat]; ok {
		return on
	}
	return categoryOn[cat]
}

// rule finds one kind of value. The match is group 1 when the pattern has
// one, else all of it; bound are the characters that may not touch it on
// either side (a key inside a longer word is no key); ok checks it further.
type rule struct {
	kind    string
	re      *lazyre.RE
	markers []string // one of these is in any text it can match
	// fold are markers too, looked for in the text in lower case, for a
	// pattern that matches its words in any case (Passport, PASSPORT)
	fold  []string
	bound string
	ok    func(string) bool
	// at checks the value at s[a:b] by what is around it: a dotted quad
	// right after "version" is no address
	at func(s string, a, b int) bool
	// fix, where set, checks the value in place of ok and may shorten it:
	// an IBAN printed in groups of four, followed by a word in capitals
	fix func(s string, a, b int) (int, int, bool)
	// back and ahead, where ahead is set, are how far before and after
	// one of fold a match can be: the pattern is only run there, as one
	// that takes its words in any case is slow over all of a long text
	back, ahead int
	// cat is what turns the rule on (Options.covers): "" the secrets
	cat string
	// field is a rule that takes a value after a field's name and = or :,
	// a space allowed between them: a value that is the next field's
	// assignment is not this one's (fieldMatches)
	field bool
	// yours is a rule the user wrote (customRules)
	yours bool
	// anyGroup takes the first group that matched, for a pattern with a
	// group in each of its alternatives
	anyGroup bool
	// groups, where set, are the kinds of a match's groups, each masked as
	// a value of its own (the user and the host of user@host), and groupOK
	// checks each
	groups  []string
	groupOK []func(string) bool
	// may, where set, is a cheap scan that is true of any text the
	// pattern can match, so a text it is false of is skipped: a run of
	// 51 base58 letters, 11 digits for a phone, a : or = for a field
	may func(string) bool
}

const (
	alnum   = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	tokenCh = alnum + "_-"
	digits  = "0123456789"
)

var rules = append([]rule{
	{kind: "PRIVATE_KEY", re: lazyre.New(`-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----[\s\S]+?-----END (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----`), markers: []string{"PRIVATE KEY"}},
	{kind: "API_KEY", re: lazyre.New(`sk-(?:ant-|proj-|or-|svcacct-|admin-)?[A-Za-z0-9_-]{20,}`), markers: []string{"sk-"}, bound: tokenCh, ok: notASlug},
	// a gateway's or a relay's own: oc_sk_…, or_sk_… (#195)
	{kind: "API_KEY", re: lazyre.New(`[a-z]{2,4}_sk_[A-Za-z0-9_-]{20,}`), markers: []string{"_sk_"}, bound: tokenCh, ok: secretValue},
	// Volcano Ark and the relays in front of it issue keys with an ark-
	// prefix (#2946)
	{kind: "API_KEY", re: lazyre.New(`ark-[A-Za-z0-9][A-Za-z0-9_-]{15,}`), markers: []string{"ark-"}, bound: tokenCh, ok: secretValue},
	{kind: "API_KEY", re: lazyre.New(`(?:gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{40,}|glpat-[A-Za-z0-9_-]{20,})`), markers: []string{"gh", "github_pat_", "glpat-"}, bound: tokenCh},
	{kind: "API_KEY", re: lazyre.New(`AIza[0-9A-Za-z_-]{35}`), markers: []string{"AIza"}, bound: tokenCh},
	{kind: "API_KEY", re: lazyre.New(`xox[abposr]-[0-9A-Za-z-]{10,}`), markers: []string{"xox"}, bound: tokenCh},
	{kind: "API_KEY", re: lazyre.New(`(?:sk|rk)_live_[0-9A-Za-z]{20,}`), markers: []string{"_live_"}, bound: tokenCh},
	{kind: "API_KEY", re: lazyre.New(`(?:AKIA|ASIA)[0-9A-Z]{16}`), markers: []string{"AKIA", "ASIA"}, bound: alnum},
	{kind: "API_KEY", re: lazyre.New(`(?:hf_[A-Za-z0-9]{30,}|gsk_[A-Za-z0-9]{40,}|xai-[A-Za-z0-9]{40,}|npm_[A-Za-z0-9]{36}|pypi-[A-Za-z0-9_-]{50,}|dop_v1_[a-f0-9]{64}|SG\.[A-Za-z0-9_-]{22}\.[A-Za-z0-9_-]{43})`),
		markers: []string{"hf_", "gsk_", "xai-", "npm_", "pypi-", "dop_v1_", "SG."}, bound: tokenCh},
	// Cloudflare's: the scannable prefixes of a user token, an account
	// token, a Global API Key and a Wrangler OAuth token (cfut_, cfat_,
	// cfk_, cfoat_; 40 characters and a checksum,
	// developers.cloudflare.com/fundamentals/api/get-started/token-formats),
	// an Origin CA key (always v1.0-, two hex runs), and a tunnel token
	// (base64 of {"a":account,"t":tunnel,"s":secret}, so it starts eyJhIjoi).
	// The unprefixed older tokens and keys are 40 letters or 37 to 45 hex
	// and have no shape of their own; they are masked by the name they sit
	// under (secretNames).
	{kind: "API_KEY", re: lazyre.New(`cf(?:ut|at|k|oat)_[A-Za-z0-9_-]{40,}`), markers: []string{"cfut_", "cfat_", "cfk_", "cfoat_"}, bound: tokenCh},
	{kind: "API_KEY", re: lazyre.New(`v1\.0-[A-Za-z0-9]{16,}-[A-Za-z0-9]{40,}`), markers: []string{"v1.0-"}, bound: tokenCh},
	{kind: "TOKEN", re: lazyre.New(`eyJhIjoi[A-Za-z0-9+/_-]{40,}={0,2}`), markers: []string{"eyJhIjoi"}, bound: tokenCh},
	// X-Auth-Key (the Global API Key) and X-Auth-User-Service-Key (the
	// Origin CA key) headers, whatever the key looks like
	{kind: "SECRET", re: lazyre.New(`(?i)x-auth-(?:user-service-)?key["']?[ \t]*[:=][ \t]*["']?([A-Za-z0-9._-]{16,})`),
		fold: []string{"x-auth-"}, ahead: 120, ok: notAVariable},
	// An R2 Access Key ID (32 hex, the id of its API token) is an id and
	// goes as written (TestIDsGoAsWritten); its Secret Access Key (64 hex)
	// is masked under a secret's name.
	{kind: "TOKEN", re: lazyre.New(`eyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`), markers: []string{"eyJ"}, bound: tokenCh},
	// the password of user:password@host, or of :password@host as a Redis
	// URL has it with no user
	{kind: "PASSWORD", re: lazyre.New(`[A-Za-z][A-Za-z0-9+.-]*://[^\s:@/?#"'<>]*:([^\s@/?#"'<>]{3,})@`), markers: []string{"://"}, ok: notAVariable, at: hiddenInURL},
	// password = …, API_KEY: "…", as .env files and configs have them
	{kind: "SECRET", re: lazyre.New(`(?i)[A-Za-z0-9_.-]*(?:` + secretNames.pattern() + `)[A-Za-z0-9_.-]*` + quote + `[ \t]*[:=][ \t]*` + quote + `(` + secretCh + `{8,})`),
		markers: secretNames.markers(), may: hasAssign, ok: secretValue, at: fieldAt, field: true},
	// an env var's name says what it holds in the upper case: a
	// SERVICE_X_KEY, a DB_PASS (#2946). The names above have a word for the
	// secret in them; these only end in one, and only in the upper case is
	// that a secret's name — in the lower case a name that ends in key is
	// code's: a sort key, a cache key, a public key (notAPlainKey turns the
	// upper-case ones of those away too).
	{kind: "SECRET", re: lazyre.New(`(?:^|[^A-Za-z0-9_.-])[A-Za-z0-9_.-]*_(?:KEY|PASS)` + quote + `[ \t]*[:=][ \t]*` + quote + `(` + secretCh + `{8,})`),
		markers: fieldNames{{"key", "key"}, {"pass", "pass"}}.markers(), may: hasAssign, ok: secretValue, at: namedSecretAt, field: true},
	// an Authorization or Cookie header's value is a secret whatever it
	// looks like: an opaque bearer token, a session value (#2946)
	{kind: "SECRET", re: lazyre.New(`(?im)^[ \t]*(?:authorization|cookie)[ \t]*:[ \t]*(\S[^\r\n]{7,})`),
		markers: fieldNames{{"authorization", "authorization"}, {"cookie", "cookie"}}.markers(), ok: headerValue},
	// a field called key and nothing more, as providers.json has one: "key":
	// "oc_sk_…" (#195). Only a long value of letters and digits both, since
	// code calls anything a key: a map's "key": "value", sort_key, keyboard.
	{kind: "SECRET", re: lazyre.New(`(?i)(?:^|[^A-Za-z0-9_.-])` + quote + `key` + quote + `[ \t]*[:=][ \t]*` + quote + `(` + secretCh + `{16,})`),
		markers: fieldNames{{"key", "key"}}.markers(), may: hasAssign, ok: secretValue, at: fieldAt, field: true},
	// a password after its name in Chinese, Japanese or Korean, as people
	// write one into a message: 密码：786kih, 密碼是 hunter2, パスワード: … .
	// Unlike password = in a config, nothing in code is called 密码, so
	// any value of four or more is taken, digits only too (CyberCaius on
	// Discord); a sentence's closing stop is no part of it.
	{kind: "PASSWORD", re: cjkNamed(cjkPasswordNames), fold: lowerAll(cjkPasswordNames), back: 64, ahead: 100, ok: notAVariable, field: true},
	// a key, a secret or a token after its name the same way: 密钥为 …,
	// 令牌是 …, 金鑰： … . A key of digits only is taken after 为, 是, ：
	// or = when it has six or more and counts nothing, so 密钥为12231241
	// is masked and 密钥为 2048 位 is left.
	{kind: "SECRET", re: cjkNamed(cjkKeyNames), fold: lowerAll(cjkKeyNames), back: 64, ahead: 100, at: keyAt, field: true},
	// an English name for one before 为, 為, 是 or ：, as a Chinese message
	// has it: apikey 为 …, token 是 …, API Key：… (CyberCaius on Discord).
	// password = … and API_KEY: … in a config are the SECRET rule's above.
	{kind: "SECRET", re: lazyre.New(`(?i)(?:` + secretNames.pattern() + `|pwd|api[ ]key|access[ ]key|secret[ ]key|key|\bpin(?:[ ]?code)?)` + quote +
		`[ \t]*(?:[为為是][ \t]*[:：]?|：)[ \t]*(?:\\?["'“「])?(` + secretCh + `{3,}[A-Za-z0-9_\-/+=~!@#%^&*])`),
		fold: cjkCopulas, back: 24, ahead: 260, at: keyAt, field: true},

	{kind: "EMAIL", re: lazyre.New(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`), markers: []string{"@"}, bound: alnum + "_%+-", ok: realEmail, at: emailAt, cat: catPersonal},
	{kind: "ID_CARD", re: lazyre.New(`[1-9]\d{5}(?:18|19|20)\d{2}(?:0[1-9]|1[0-2])(?:0[1-9]|[12]\d|3[01])\d{3}[\dXx]`), bound: alnum, may: digitRun(17), ok: chineseID, cat: catPersonal},
	{kind: "PHONE", re: lazyre.New(`(?:\+?86[- ]?)?1[3-9]\d{9}`), bound: alnum, may: digitRun(11), at: phoneAt, cat: catPersonal},
	{kind: "BANK_CARD", re: lazyre.New(`[3-6]\d{3}(?:[ -]?\d{4}){2,3}(?:[ -]?\d{1,3})?`), bound: alnum, may: spacedDigits(12), ok: luhn, cat: catPersonal},
}, append(moreRules, cryptoRules...)...)

// cjkPasswordNames are what a password is called in Chinese, Japanese and
// Korean.
var cjkPasswordNames = []string{"密码", "密碼", "口令", "PIN码", "PIN碼", "PIN 码", "安全码", "安全碼", "パスワード", "暗証番号", "비밀번호", "암호", "비번"}

// cjkKeyNames are what a key, a secret or a token is called in Chinese,
// Simplified and Traditional, Japanese and Korean.
var cjkKeyNames = []string{
	"密钥", "密鑰", "秘钥", "秘鑰", "私钥", "私鑰", "金钥", "金鑰", "令牌", "权杖", "權杖", "授权码", "授權碼",
	"秘密鍵", "トークン", "シークレット", "APIキー", "アクセスキー",
	"토큰", "비밀키", "API 키", "API키",
}

// cjkCopulas are what stands between a name and its value in a Chinese
// message: 为, 為, 是, a full-width colon.
var cjkCopulas = []string{"为", "為", "是", "："}

// lowerAll is names as fold has them, in lower case.
func lowerAll(names []string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = strings.ToLower(n)
	}
	return out
}

// cjkNamed is a value after one of names: after ：, :, =, 为, 為, 是, は
// or 는, quoted or not, or after nothing but a space.
func cjkNamed(names []string) *lazyre.RE {
	return lazyre.New(`(?i)(?:` + strings.Join(names, "|") + `)[ \t]*(?:[:：=][ \t]*|[为為是][ \t]*[:：]?[ \t]*|は[ \t]*|는[ \t]*)?(?:\\?["'“「])?(` + secretCh + `{3,63}[A-Za-z0-9_\-/+=~!@#%^&*])`)
}

// fieldNames are what a field that holds a secret is called: a pattern for
// each name, and text that any match of it has in it, so a rule's markers
// and the names its pattern takes come from one list and can't drift apart.
type fieldNames []struct{ re, marker string }

// secretNames are what a field holding a secret has in its name:
// DB_PASSWORD, apiKey, x-api-key, client_secret.
var secretNames = fieldNames{
	{"password", "pass"}, {"passwd", "pass"},
	// an exchange's API passphrase (OKX, Coinbase, KuCoin)
	{"passphrase", "pass"},
	{"secret", "secret"},
	{"token", "token"},
	{`api[_-]?key`, "key"}, {`access[_-]?key`, "key"}, {`private[_-]?key`, "key"}, {`priv[_-]?key`, "key"},
	{"credential", "credential"},
}

func (f fieldNames) pattern() string {
	res := make([]string, len(f))
	for i, n := range f {
		res[i] = n.re
	}
	return strings.Join(res, "|")
}

// markers are each name's marker as a name is written in lower case, in
// upper case and capitalised: password, PASSWORD, Password, apiKey.
func (f fieldNames) markers() []string {
	var out []string
	for _, n := range f {
		for _, m := range []string{n.marker, strings.ToUpper(n.marker), strings.ToUpper(n.marker[:1]) + n.marker[1:]} {
			if !slices.Contains(out, m) {
				out = append(out, m)
			}
		}
	}
	return out
}

const (
	// quote is a field's or a value's quote, if it has one: " or ', or \"
	// in JSON written inside a string
	quote = `(?:\\?["'])?`
	// secretCh are the characters of a secret's value
	secretCh = `[A-Za-z0-9_\-./+=~!@#%^&*]`
)

type span struct {
	start, end int
	kind       string
	by         string  // which finder found it: one of the By constants
	score      float64 // the model's score for one it found, else 0
	// bare: a whole bare value of JSON text (inStrings), whose
	// placeholder goes in quoted
	bare bool
}

// Which finder found a value (Hit.By): magpie's rules, the user's own
// rules, the user's words, the local model (with the Chinese names it
// brings, which run only with it), or a value masked before (known.go).
const (
	ByRule  = "rule"
	ByYours = "yours"
	ByWord  = "word"
	ByModel = "model"
	ByKnown = "known"
)

// What is done with a value of a kind (Options.Actions) other than
// masking it.
const (
	Warn  = "warn"  // sent as written, and recorded
	Block = "block" // masked, and the request held back
)

// Hit is one value found: its kind, the finder that found it, the
// placeholder it went as (or would have, for one sent as written), what
// was done with it ("" masked, Warn, Block) and its Hint. It never holds
// the value itself.
type Hit struct {
	Kind, By, Placeholder, Action string
	Head                          string
	Len                           int
}

// Hint is as much of v as may be kept where v itself may not: its first
// character (the first few of a key's, which name its kind: sk-, ghp_)
// and how many characters it has.
func Hint(kind, v string) (head string, n int) {
	n = utf8.RuneCountInString(v)
	if n < 2 {
		return "", n
	}
	k := 1
	if _, personal := kindCats[kind]; !personal && kind != "TERM" && n >= 16 {
		// a key's prefix, up to where its random part starts
		k = 0
		for _, c := range v {
			if k >= 4 || !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ-_", c) {
				break
			}
			k++
			if c == '-' || c == '_' {
				break
			}
		}
		k = max(k, 1)
	}
	r := []rune(v)
	return string(r[:k]), n
}

// Mask swaps what o covers in s for placeholders, and says how many.
func Mask(s string, o Options) (string, int) {
	o.sent = true
	return mask(s, withModel(o, []string{s}), o.put(), false)
}

// Preview is Mask with nothing remembered: each value goes as the
// placeholder, or with Options.Shape the made-up key, it would have (a
// user name its made-up name, an IP address its public-ip- name), which
// isn't kept for Restore or as a value seen before (known.go).
func Preview(s string, o Options) string {
	put := tag
	if o.Shape {
		put = func(kind, v string) string {
			name, k := splitName(v)
			if f, ok := shapeOf(kind, k); ok {
				return name + f
			}
			return tag(kind, v)
		}
	}
	tagOrShape := put
	put = func(kind, v string) string {
		if kind == "USERNAME" {
			return standInOf(v) // a user name's made-up name (shape.go)
		}
		if kind == "IP" {
			if at, _, ok := ipStandIns(v); ok {
				return at(0) // an address's public-ip- name (shape.go)
			}
		}
		return tagOrShape(kind, v)
	}
	out, _ := mask(s, withModel(o, []string{s}), put, false)
	return out
}

// mask swaps what o covers in s for what put makes of each value.
//
// escaped says s holds JSON text of its own (asJSON: a tool call's
// arguments), which the vendor reads after one more unescaping. There the
// finders read s as the vendor does (unescapedView): the \n before
// @mcp.tool is a newline, not an n that starts an address, and the \n
// before jo@quill.dev is no letter of it either. No value starts or ends
// inside an escape (outsideEscapes), and what is kept to put back is the
// value as it reads unescaped, so Restore, which escapes it again in
// arguments, gives the agent what it wrote. Read as plain text, the n of
// a \n went as the first letter of n@mcp.tool, the backslash was left
// before the placeholder (\{{EMAIL_…}}), the arguments were JSON no
// longer, and Ollama Cloud turned away every turn that replayed the call
// with 400 "invalid tool call arguments" (#3022).
func mask(raw string, o Options, put func(kind, v string) string, escaped bool) (string, int) {
	if len(raw) < 3 {
		return raw, 0
	}
	s := raw // what the finders read: as long as raw, a place in one is the same in the other
	if escaped {
		s = unescapedView(raw)
		put = unescapedPut(put)
	}
	var found []span
	sASCIIChecked, sASCII := false, false
	for _, w := range o.Words {
		if w = strings.TrimSpace(w); len(w) < 2 {
			continue
		}
		// a date is matched as that date, however it is written (dateword.go)
		if spans, ok := dateSpans(s, w); ok {
			found = append(found, spans...)
			continue
		}
		// next finds w at or after i; one inside a longer word, where the
		// user asked for whole words, is passed over a letter at a time, so
		// "XABC ABC" still finds the second
		var lowerStack [64]byte
		var lowerW []byte
		var anyRe *regexp.Regexp
		useASCIIFold := false
		if o.WordsAnyCase {
			if isASCIIBytes(w) {
				if !hasCrossScriptASCIIFold(w) {
					useASCIIFold = true
				} else {
					if !sASCIIChecked {
						sASCIIChecked, sASCII = true, isASCIIBytes(s)
					}
					useASCIIFold = sASCII
				}
			}
			if useASCIIFold {
				if len(w) <= len(lowerStack) {
					lowerW = lowerStack[:len(w)]
				} else {
					lowerW = make([]byte, len(w))
				}
				for k := 0; k < len(w); k++ {
					c := w[k]
					if c >= 'A' && c <= 'Z' {
						c += 'a' - 'A'
					}
					lowerW[k] = c
				}
			} else {
				anyRe = anyCase(w)
			}
		}
		for i := 0; i <= len(s); {
			a, b := -1, -1
			switch {
			case useASCIIFold:
				if j := indexFoldASCII(s[i:], lowerW); j >= 0 {
					a, b = i+j, i+j+len(lowerW)
				}
			case anyRe != nil:
				if m := anyRe.FindStringIndex(s[i:]); m != nil {
					a, b = i+m[0], i+m[1]
				}
			default:
				if j := strings.Index(s[i:], w); j >= 0 {
					a, b = i+j, i+j+len(w)
				}
			}
			if a < 0 {
				break
			}
			if o.WordsWhole && !wholeWord(s, a, b) {
				_, n := utf8.DecodeRuneInString(s[a:])
				i = a + max(n, 1)
				continue
			}
			found = append(found, span{a, b, "TERM", ByWord, 0, false})
			i = max(b, a+1)
		}
	}
	found = append(found, ruleSpans(s, o)...)
	// after the rules', so where a rule finds the same value it keeps the
	// kind it has always had
	if o.sent {
		// the model was asked about raw
		now := modelSpans(raw, o)
		kept := sentSpans(sentModel, raw, o, func() []span { return now })
		learnLate(raw, now, kept, o, escaped)
		found = append(found, kept...)
		found = append(found, sentSpans(sentKnown, s, o, func() []span { return knownSpans(s, o) })...)
	} else {
		found = append(found, modelSpans(raw, o)...) // the model was asked about raw
		found = append(found, knownSpans(s, o)...)
	}
	if escaped {
		found = inStrings(raw, outsideEscapes(raw, found))
	}
	found = noNumbers(s, noIDs(s, found))
	if o.sent {
		noteScores(raw, found) // what is masked for a vendor, not a preview
	}
	return apply(raw, found, put, o)
}

// ruleSpans are what the rules, magpie's and the user's own, find in s,
// the text the finders read.
func ruleSpans(s string, o Options) []span {
	return memoRules(s, o, func() []span {
		if len(s) >= ruleMemoMin {
			ruleRuns.Add(1)
		}
		var found []span
		all := rules
		if o.Secrets && len(o.Rules) > 0 {
			// the user's first: where one of theirs and one of magpie's find
			// the same value, it goes by the name they gave it
			all = append(customRules(o.Rules), rules...)
		}
		lower := ""
		// split are matches a rule took apart into values of their own
		// (rkato@box17 as a user and a host): what another rule found from
		// the same place in them, an email, goes
		var split []span
		for _, r := range all {
			if !o.covers(r.cat) {
				continue
			}
			if len(r.markers) > 0 && !containsAny(s, r.markers) {
				continue
			}
			if r.may != nil && !r.may(s) {
				continue
			}
			if len(r.fold) > 0 {
				if lower == "" {
					lower = lowerASCII(s)
				}
				if !containsAny(lower, r.fold) {
					continue
				}
			}
			for _, m := range r.matches(s, lower) {
				if len(r.groups) > 0 {
					took := false
					for g, kind := range r.groups {
						if a, b := m[2*g+2], m[2*g+3]; a >= 0 && r.takes(s, a, b, r.groupOK[g]) {
							found = append(found, span{a, b, kind, r.by(), 0, false})
							took = true
						}
					}
					if took {
						split = append(split, span{m[2], m[1], "", "", 0, false})
					}
					continue
				}
				a, b := m[0], m[1]
				for g := 1; 2*g+1 < len(m); g++ {
					if m[2*g] >= 0 {
						a, b = m[2*g], m[2*g+1]
						break
					}
					if !r.anyGroup {
						break
					}
				}
				ok := r.ok
				if r.fix != nil {
					var good bool
					if a, b, good = r.fix(s, a, b); !good {
						continue
					}
					ok = nil
				}
				if r.takes(s, a, b, ok) {
					found = append(found, span{a, b, r.kind, r.by(), 0, false})
				}
			}
		}
		for _, sp := range split {
			found = slices.DeleteFunc(found, func(f span) bool {
				return f.kind == "EMAIL" && f.start == sp.start && f.end <= sp.end
			})
		}
		return found
	})
}

// learnLate makes known what the model finds in raw now that it didn't
// the first time raw was sent on o.Route (now, beside kept): raw goes as
// it went, but a value in it the model has read since is masked in new
// text, as it would be had raw been masked with it (known.go). Nothing
// is told (o.Seen): it isn't masked here.
func learnLate(raw string, now, kept []span, o Options, escaped bool) {
	var late []span
	for _, f := range now {
		if !slices.ContainsFunc(kept, func(k span) bool { return k.start == f.start && k.end == f.end && k.kind == f.kind }) {
			late = append(late, f)
		}
	}
	if len(late) == 0 {
		return
	}
	if escaped {
		late = outsideEscapes(raw, late)
	}
	noteScores(raw, late)
	o.Seen = nil
	put := o.put()
	if escaped {
		put = unescapedPut(put)
	}
	apply(raw, late, put, o)
}

// by is the finder r is, for Hit.By.
func (r rule) by() string {
	if r.yours {
		return ByYours
	}
	return ByRule
}

// matches are r's matches in s, lower being lowerASCII(s), as
// FindAllStringSubmatchIndex has them: in all of s, or, for a rule with
// ahead set, only around its fold markers.
func (r rule) matches(s, lower string) [][]int {
	if r.ahead == 0 {
		return r.findAll(s)
	}
	var wins [][2]int
	for _, f := range r.fold {
		for i := 0; ; {
			j := strings.Index(lower[i:], f)
			if j < 0 {
				break
			}
			at := i + j
			i = at + len(f)
			// from the line's start, or from where a word starts no further
			// back than back: what the pattern takes for the text's start is
			// where a line or a word starts in s too. The line's start is
			// looked for no further back than that: a text of one long
			// line, as a request body is, isn't read back to its start for
			// each marker.
			start := max(0, at-r.back)
			if nl := strings.LastIndexByte(s[start:at], '\n'); nl >= 0 {
				start += nl + 1
			} else if start > 0 {
				for start < at && (strings.IndexByte(alnum+"_.-", s[start-1]) >= 0 || s[start]&0xc0 == 0x80) {
					start++
				}
				if start == at && strings.IndexByte(alnum+"_", s[at-1]) >= 0 {
					continue // inside a longer word
				}
			}
			wins = append(wins, [2]int{start, min(len(s), i+r.ahead)})
		}
	}
	sort.Slice(wins, func(i, j int) bool { return wins[i][0] < wins[j][0] })
	var out [][]int
	for k := 0; k < len(wins); k++ {
		w := wins[k]
		for k+1 < len(wins) && wins[k+1][0] <= w[1] {
			k++
			w[1] = max(w[1], wins[k][1])
		}
		for _, m := range r.findAll(s[w[0]:w[1]]) {
			for x := range m {
				if m[x] >= 0 {
					m[x] += w[0]
				}
			}
			out = append(out, m)
		}
	}
	return out
}

// findAll are r's matches in s: each of them, or, for a rule that reads
// a field's value after its name (field), none whose value is the next
// field (fieldMatches).
func (r rule) findAll(s string) [][]int {
	if r.field {
		return fieldMatches(r.re.Regexp(), s)
	}
	return r.re.FindAllStringSubmatchIndex(s, -1)
}

// lowerASCII is s with its ASCII letters in lower case, as long as s, so a
// place in one is the same place in the other (a byte of a character
// outside ASCII is never an ASCII letter). It is s itself, not a copy,
// where s has no capital.
func lowerASCII(s string) string {
	i := 0
	for i < len(s) && !('A' <= s[i] && s[i] <= 'Z') {
		i++
	}
	if i == len(s) {
		return s
	}
	b := []byte(s)
	for ; i < len(b); i++ {
		if c := b[i]; 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// takes says s[a:b] is a value r masks: nothing it may not touch beside
// it, and its checks pass.
func (r rule) takes(s string, a, b int, ok func(string) bool) bool {
	if b <= a {
		return false
	}
	if r.bound != "" && (a > 0 && strings.IndexByte(r.bound, s[a-1]) >= 0 || b < len(s) && strings.IndexByte(r.bound, s[b]) >= 0) {
		return false
	}
	if ok != nil && !ok(s[a:b]) {
		return false
	}
	return r.at == nil || r.at(s, a, b)
}

// apply swaps each of found in s for what put makes of its value, the
// first and longest where they overlap, nothing inside a placeholder. A
// value o allows is left as it is, and one of a kind o warns of is left
// and told. A warned value does not hide a mask or a block inside it:
// it is left and told, and the inner value is masked too (#9232).
// o.Seen, where set, is told of each.
//
// Where one of two overlapping values is the user's own (a rule or a
// word of theirs), what the other has past it is masked still, as a
// value of its own (pastUsers): the user's rule adds to what is masked
// and never stops magpie's from masking.
//
// The user's Masked words win over Never mask: a value on both lists is
// masked, and so is a word inside a value Never mask lets go, since of
// two things the user asked for the one that keeps the value from the
// vendor is the safe one. Never mask wins over everything else, the
// user's own rules too: a value it names is the exception to them. It
// holds from the next text on: a text sent masked on o.Route before
// keeps its value masked, so a vendor's cache of it still matches
// (allowkept.go).
func apply(s string, found []span, put func(kind, v string) string, o Options) (string, int) {
	if len(found) == 0 {
		return s, 0
	}
	// nothing inside a placeholder already there, or a made-up key
	found = outsideShapes(s, found)
	if strings.Contains(s, "{{") {
		for _, p := range placeholderRe.FindAllStringIndex(s, -1) {
			found = slices.DeleteFunc(found, func(f span) bool { return f.start < p[1] && f.end > p[0] })
		}
		if len(found) == 0 {
			return s, 0
		}
	}
	// the first to start, and of those the longest, wins where they overlap;
	// of two the same, the rule found first, so a value's placeholder is the
	// same every time (an API key in API_KEY=… is an API_KEY, not a SECRET)
	sort.SliceStable(found, func(i, j int) bool {
		if found[i].start != found[j].start {
			return found[i].start < found[j].start
		}
		return found[i].end > found[j].end
	})
	var b strings.Builder
	last, next, n := 0, 0, 0 // next: where the next value may start
	kept := 0                // the end of a value let go; only a word is masked before it
	// the end of a value a Never mask pattern let go: a key inside it,
	// which no pattern lets go, is masked still (keyInPattern)
	keptWild := 0
	// a text sent on a route keeps what was masked in it before, Never
	// mask added since or not (allowkept.go): its hash, once one is needed
	remember := o.sent && o.Route != ""
	var text uint64
	textOf := func() uint64 {
		if text == 0 {
			text = keptText(o.Route, s) | 1
		}
		return text
	}
	nextBy := "" // the finder of the value that ends at next
	warnEnd := 0 // the end of the value warned of before
	warnBy := "" // the finder of that value
	for _, f := range found {
		act := o.Actions[f.kind]
		if act != Warn && act != Block {
			act = ""
		}
		if f.start < next {
			a, ok := pastUsers(s, f, next, nextBy)
			if !ok {
				continue
			}
			f.start = a
		}
		if act == Warn && f.start < warnEnd {
			// a warn inside a value warned of is not told again
			a, ok := pastUsers(s, f, warnEnd, warnBy)
			if !ok {
				continue
			}
			f.start = a
		}
		if f.start < kept && f.by != ByWord {
			continue
		}
		if f.start < keptWild && f.by != ByWord && !keyInPattern(f) {
			continue
		}
		v := s[f.start:f.end]
		kind := f.kind
		if f.by == ByYours {
			// a rule of the user's own lets its value go only written out
			// in full, whatever the user named its kind
			kind = ""
		}
		if f.by != ByWord && o.allows(kind, v) && (!remember || !maskedBefore(textOf(), v)) {
			if o.allowsWhole(v) {
				kept = max(kept, f.end)
			} else {
				keptWild = max(keptWild, f.end)
			}
			continue
		}
		h := Hit{Kind: f.kind, By: f.by, Action: act}
		h.Head, h.Len = Hint(f.kind, v)
		if act == Warn {
			// a value warned of goes as written, and so moves no cursor:
			// a mask or a block inside it still masks (#9232)
			warnEnd, warnBy = f.end, f.by
			if o.Seen != nil {
				h.Placeholder = tag(f.kind, v)
				o.Seen(h)
			}
			continue
		}
		next, nextBy = f.end, f.by
		if b.Cap() == 0 {
			b.Grow(len(s) + 64)
		}
		b.WriteString(s[last:f.start])
		h.Placeholder = put(f.kind, v)
		if f.bare {
			b.WriteString(`"` + h.Placeholder + `"`)
		} else {
			b.WriteString(h.Placeholder)
		}
		if remember {
			keepMasked(textOf(), v)
		}
		if o.Seen != nil {
			o.Seen(h)
		}
		last, n = f.end, n+1
	}
	b.WriteString(s[last:])
	return b.String(), n
}

// pastUsers is where the part of f, a value that starts before next, the
// end of the value masked before it (found by winner), starts past that
// value, with the separators there (/ . : and spaces) left out; false
// when there is no such part of minCustomLen bytes or more, or neither
// value is the user's own and f is not a known value. A user's rule for a
// domain took "aaa.com.cn" out of https://aaa.com.cn/2dP9…vud/, and the
// token another finder had from "cn/" on went as written, while with no
// rule for the domain it was masked (LisonFan, #8552). A known value was
// masked whole before, so none of it goes as written for starting in
// another: the domain is known too once the rule has masked it, and stays
// known with the rule taken out. Between magpie's other finders the first
// and longest wins, as before.
func pastUsers(s string, f span, next int, winner string) (int, bool) {
	users := func(by string) bool { return by == ByYours || by == ByWord }
	if f.end <= next || !users(f.by) && !users(winner) && f.by != ByKnown {
		return 0, false
	}
	a := next
	for a < f.end && s[a] < utf8.RuneSelf && !wordByte(s[a]) {
		a++
	}
	return a, f.end-a >= minCustomLen
}

func containsAny(s string, subs []string) bool {
	for _, x := range subs {
		if strings.Contains(s, x) {
			return true
		}
	}
	return false
}
