package codex

import (
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/provider"
)

// The ChatGPT backend's front sets cookies that pin a client to one of its
// load balancers and backends (__oailb, __cflb) and say it passed
// Cloudflare (__cf_bm, cf_clearance and the like). Codex keeps them in a
// jar and sends them back on every later request to ChatGPT, over HTTP
// and in the WebSocket's handshake (codex-rs http-client
// chatgpt_cloudflare_cookies.rs, chatgpt_routing_affinity.rs). magpie
// sent none, so each request of a turn could land on a backend that
// hadn't admitted it (PaulT on Discord: 6.2 Astra and Sol at Ultrafast on
// two Pro accounts answered 529 server_is_overloaded over and over, while
// the same accounts in Codex never did).
//
// The jar is one account's, as Codex's is one process's: two accounts in
// magpie are two Codex installs, and a pin one account was given never
// goes out with another's requests. Only the names Codex keeps are kept.

// cookieNames are the cookies Codex keeps (is_allowed_cloudflare_cookie_name,
// codex-rs 0.173).
var cookieNames = map[string]bool{
	"__cf_bm": true, "__cflb": true, "__cfruid": true, "__cfseq": true,
	"__cfwaitingroom": true, "__oailb": true, "_cfuvid": true,
	"cf_clearance": true, "cf_ob_info": true, "cf_use_ob": true,
}

func cookieKept(name string) bool {
	return cookieNames[name] || strings.HasPrefix(name, "cf_chl_")
}

// jarIdle is how long an account's jar is kept unused; the cookies
// in it say for themselves how long they last.
const jarIdle = 6 * time.Hour

var Jars = struct {
	sync.Mutex
	ByAcct map[string]*codexJar
}{ByAcct: map[string]*codexJar{}}

type codexJar struct {
	jar *cookiejar.Jar
	at  time.Time
}

// cookieURL is u when it is the ChatGPT backend's (provider.CodexBase's
// host and scheme), the only place the jar's cookies come from and go to.
func cookieURL(u *url.URL) (*url.URL, bool) {
	if u == nil {
		return nil, false
	}
	base, err := url.Parse(provider.CodexBase)
	if err != nil || base.Host == "" || !strings.EqualFold(u.Host, base.Host) {
		return nil, false
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "wss":
		scheme = "https"
	case "ws":
		scheme = "http"
	}
	if scheme != strings.ToLower(base.Scheme) {
		return nil, false
	}
	c := *u
	c.Scheme = scheme
	return &c, true
}

func jarOf(acct string, create bool) *cookiejar.Jar {
	now := time.Now()
	Jars.Lock()
	defer Jars.Unlock()
	if j, ok := Jars.ByAcct[acct]; ok {
		j.at = now
		return j.jar
	}
	if !create {
		return nil
	}
	if len(Jars.ByAcct) >= 256 {
		for k, j := range Jars.ByAcct {
			if now.Sub(j.at) > jarIdle {
				delete(Jars.ByAcct, k)
			}
		}
	}
	jar, _ := cookiejar.New(nil)
	Jars.ByAcct[acct] = &codexJar{jar: jar, at: now}
	return jar
}

// SendCookies puts the cookies acct's replies set for req's URL on
// req, beside any it carries already (a name it carries is left as it is).
func SendCookies(req *http.Request, acct string) {
	if acct == "" || req == nil {
		return
	}
	u, ok := cookieURL(req.URL)
	if !ok {
		return
	}
	jar := jarOf(acct, false)
	if jar == nil {
		return
	}
	has := map[string]bool{}
	for _, c := range req.Cookies() {
		has[c.Name] = true
	}
	var add []string
	for _, c := range jar.Cookies(u) {
		if cookieKept(c.Name) && !has[c.Name] {
			add = append(add, c.Name+"="+c.Value)
		}
	}
	if len(add) == 0 {
		return
	}
	v := strings.Join(add, "; ")
	if was := req.Header.Get("Cookie"); was != "" {
		v = was + "; " + v
	}
	req.Header.Set("Cookie", v)
}

// HeardCookies keeps the cookies Codex keeps from acct's reply to
// req.
func HeardCookies(acct string, req *http.Request, res *http.Response) {
	if acct == "" || req == nil || res == nil {
		return
	}
	u, ok := cookieURL(req.URL)
	if !ok {
		return
	}
	var keep []*http.Cookie
	for _, c := range res.Cookies() {
		if cookieKept(c.Name) {
			keep = append(keep, c)
		}
	}
	if len(keep) == 0 {
		return
	}
	jarOf(acct, true).SetCookies(u, keep)
}
