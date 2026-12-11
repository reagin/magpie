package workbuddy

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// Where WorkBuddy's plan is; vars so tests can point them elsewhere.
var (
	wbEndpoint = "https://copilot.tencent.com"
	// aiEndpoint is WorkBuddy AI's, the international build's.
	aiEndpoint = "https://www.workbuddy.ai"
	// UAVersion is the WorkBuddy desktop version the User-Agent carries.
	// copilot.tencent.com's gateway rejects a request whose User-Agent it
	// doesn't recognise with code 10085 ("请求不合法"), so every call to it —
	// chat and billing alike — must go out as WorkBuddy/<version>.
	UAVersion = "5.5.6"
)

// Site is one WorkBuddy build: the Chinese one or WorkBuddy AI.
type Site struct {
	ID, Name, website string
	AuthID            string  // its account file, <authID>.info
	platform          string  // what its sign-in says it is
	Endpoint          *string // its API root
}

var (
	CN = &Site{ID: "workbuddy", Name: "WorkBuddy", website: "https://www.codebuddy.cn",
		AuthID: "workbuddy-desktop", platform: "workbuddy", Endpoint: &wbEndpoint}
	AI = &Site{ID: AIID, Name: "WorkBuddy AI", website: "https://www.workbuddy.ai",
		AuthID: "workbuddy-desktop-ai", platform: "workbuddy-ai", Endpoint: &aiEndpoint}
)

// AIID is WorkBuddy AI's subscription, the international build's.
const AIID = "workbuddy-ai"

// SiteOf is the site of a subscription id, nil for neither.
func SiteOf(id string) *Site {
	switch id {
	case CN.ID:
		return CN
	case AI.ID:
		return AI
	}
	return nil
}

// API is the site's API root: auth and billing sit under it.
func (w *Site) API() string { return strings.TrimRight(*w.Endpoint, "/") }

// Creds is a WorkBuddy account's tokens and where they are served, as the
// auth store and the sign-in name them.
type Creds struct {
	UID              string `json:"uid"`
	Access           string `json:"accessToken"`
	Refresh          string `json:"refreshToken"`
	ExpiresAt        int64  `json:"expiresAt"`        // unix ms, when the access token lapses
	RefreshExpiresAt int64  `json:"refreshExpiresAt"` // unix ms, when the refresh token lapses
	Domain           string `json:"domain"`
	TokenType        string `json:"tokenType,omitempty"`
}

// AuthPath is where WorkBuddy keeps the signed-in session, per platform,
// as its file-authentication-storage does: <shared data>/auth/<id>.info.
// Both builds share the folder, each with its own file.
func AuthPath(w *Site) string {
	home, _ := os.UserHomeDir()
	var base string
	switch OS {
	case "darwin":
		base = filepath.Join(home, "Library", "Application Support", "CodeBuddyExtension")
	case "windows":
		base = filepath.Join(home, "AppData", "Local", "CodeBuddyExtension")
	default:
		base = filepath.Join(home, ".local", "share", "CodeBuddyExtension")
	}
	return filepath.Join(base, "Data", "Public", "auth", w.AuthID+".info")
}

// OS is the system AuthPath is for; a test forces another.
var OS = runtime.GOOS

// StoredSession is the shape of the auth store's session: the account and
// its tokens. The tokens are plain strings while credential protection is
// off (the default); when it is on they are objects magpie can't read, and
// the account is then taken as not readable.
type StoredSession struct {
	Account struct {
		UID         string          `json:"uid"`
		Nickname    json.RawMessage `json:"nickname"`
		PhoneNumber json.RawMessage `json:"phoneNumber"`
	} `json:"account"`
	Auth struct {
		AccessToken      json.RawMessage `json:"accessToken"`
		RefreshToken     json.RawMessage `json:"refreshToken"`
		ExpiresAt        int64           `json:"expiresAt"`
		ExpiresIn        int64           `json:"expiresIn"`
		RefreshExpiresAt int64           `json:"refreshExpiresAt"`
		RefreshExpiresIn int64           `json:"refreshExpiresIn"`
		Domain           string          `json:"domain"`
		TokenType        string          `json:"tokenType"`
	} `json:"auth"`
}

// PlainString reads a JSON value that is a plain string, "" for anything else
// (an encrypted-field object magpie doesn't decrypt).
func PlainString(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return ""
}

// RestrictedHint is what magpie adds to WorkBuddy's 403 code 11140
// "request illegal" (#1849), whose displayMsg says "Your account has been
// restricted due to unusual activity": the account, not the request, is
// out until WorkBuddy lifts the restriction, which its appeal asks for.
// The gateway reads it as the account restricted (failRestricted), the
// plugin adds the same words, and the Routing page says it apart.
const RestrictedHint = "WorkBuddy restricted this account for unusual activity; it stays out until WorkBuddy lifts that, which an appeal (Submit feedback in WorkBuddy) asks for"

// ZCodeRestrictedHint is what the ZCode plugin (0.1.27 on) adds to the
// Start Plan's 405 code 3012, "request has been blocked due to unusual
// activity": ZCode's risk control blocked the account, ZCode's own app
// included (plugins#348), until ZCode support lifts it. The gateway reads
// it as the account restricted (failRestricted), and the Routing page says
// it apart.
const ZCodeRestrictedHint = "ZCode's risk control blocked this account for unusual activity (code 3012); it rests, and the group's other providers are used. If the ZCode app fails on this account too, only ZCode support can lift the block"

// restrictedWords are the restriction as WorkBuddy's 11140 words it in
// its displayMsg and displayTips: English, Simplified and Traditional
// Chinese.
var restrictedWords = lazyre.New(`(?i)account has been restricted due to unusual activity|账号存在异常行为|帳號存在異常行為`)

// restrictedCode is WorkBuddy's code for an account it restricted.
const restrictedCode = 11140

// Restricted says body is WorkBuddy's refusal of a restricted account:
// its code 11140 (top level, or under data or error, as a number or a
// string), or its displayMsg's words. Only for a WorkBuddy answer: another
// vendor's 11140 is its own.
func Restricted(status int, body []byte) bool {
	if status < 400 {
		return false
	}
	var v map[string]any
	if json.Unmarshal(body, &v) == nil {
		codes := []any{v["code"]}
		for _, k := range []string{"data", "error"} {
			if in, ok := v[k].(map[string]any); ok {
				codes = append(codes, in["code"])
			}
		}
		for _, c := range codes {
			switch c := c.(type) {
			case float64:
				if c == restrictedCode {
					return true
				}
			case string:
				if c == strconv.Itoa(restrictedCode) {
					return true
				}
			}
		}
	}
	return restrictedWords.Match(body)
}

// Tokens caches each account's freshest tokens (by site and uid), so a token
// refreshed for one request is used by the next; WorkBuddy's own file is
// never written, and a magpie-added account's refresh goes to logins.json.
var Tokens = struct {
	sync.Mutex
	M map[string]Creds
}{M: map[string]Creds{}}

// wbNum is a capacity the billing API sends as a JSON string ("3300",
// "438.88000002"), though it occasionally comes as a bare number; it parses
// either, and an empty or unparseable value reads as 0.
type wbNum float64

func (n *wbNum) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*n = 0
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return err
	}
	*n = wbNum(f)
	return nil
}

// BusinessError is a WorkBuddy business error: its code lets a poll loop tell a
// "come back" answer (retry) from a real failure.
type BusinessError struct {
	Code int
	Msg  string
}

func (e *BusinessError) Error() string {
	if e.Msg != "" {
		return e.Msg
	}
	return fmt.Sprintf("error %d", e.Code)
}

// TextOnly marks the models of ms whose images w drops as taking none,
// whatever WorkBuddy's config says: WorkBuddy AI's GLM models. On
// 2026-10-13, with a real WorkBuddy AI account (Yirasumi on Discord),
// www.workbuddy.ai's /v3/config marked every model supportsImages: true,
// but a chat to glm-5.3-flash, glm-5.3 or glm-5.2 came back saying
// "[System reminder: the current model does not support images. Content
// filtered. ...]": the server had taken the image out. Its other models
// (deepseek-v4.1-flash, kimi, gemini, grok, gpt) read them, and WorkBuddy
// (China)'s glm-5.3-flash does too, so this is WorkBuddy AI's GLM family
// alone. Said text-only, magpie's image-describing model reads the image
// for them; a user's own answer (settings' ModelImages) still wins over
// this, in entryFor. ms is not changed; the result is a copy.
func (w *Site) TextOnly(ms []catalog.Model) []catalog.Model {
	if w.ID != AIID {
		return ms
	}
	out := slices.Clone(ms)
	for i := range out {
		if strings.HasPrefix(out[i].ID, "glm-") {
			no := false
			out[i].Images, out[i].ImageInput = false, &no
		}
	}
	return out
}
