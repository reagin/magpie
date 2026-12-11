package cursor

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/platform/proc"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// Executable finds the cursor-agent CLI: the one magpie downloaded
// (install.go), else the machine's own, on PATH or where installers
// put it (proc.FindTool), as Claude Code is found; a var so tests can fake
// it.
var Executable = func() string {
	if p, _ := Downloaded(); p != "" {
		return p
	}
	if p := proc.FindTool("cursor-agent"); p != "" {
		return p
	}
	if p := proc.FindTool("agent"); p != "" && isAgent(p) {
		return p
	}
	return ""
}

// isAgent tells Cursor's `agent` from any other program by that name.
func isAgent(path string) bool {
	real, err := filepath.EvalSymlinks(path)
	return err == nil && strings.Contains(real, "cursor-agent")
}

// ParseAbout reads `cursor-agent about --format json`: the email and
// plan, and whether it printed that JSON at all — after a line of its own
// (an update notice), too.
func ParseAbout(out []byte) (user, plan string, said bool) {
	s := strings.TrimSpace(Ansi.ReplaceAllString(string(out), ""))
	if i := strings.Index(s, "{"); i > 0 {
		s = s[i:]
	}
	var about struct {
		SubscriptionTier string `json:"subscriptionTier"`
		UserEmail        string `json:"userEmail"`
	}
	if json.Unmarshal([]byte(s), &about) != nil {
		return "", "", false
	}
	return strings.TrimSpace(about.UserEmail), strings.TrimSpace(about.SubscriptionTier), true
}

var (
	Ansi   = lazyre.New(`\x1b\[[0-9;?]*[A-Za-z]`)
	modelL = lazyre.New(`^([A-Za-z0-9][\w.:-]*) - (.+)$`)
)

func ParseModels(out string) []catalog.Model {
	var ms []catalog.Model
	s := bufio.NewScanner(strings.NewReader(Ansi.ReplaceAllString(out, "")))
	for s.Scan() {
		m := modelL.FindStringSubmatch(strings.TrimSpace(s.Text()))
		if m == nil {
			continue
		}
		// some names come with zero-width spaces and doubled ones
		name := strings.Join(strings.Fields(strings.ReplaceAll(m[2], "\u200b", "")), " ")
		name = strings.TrimSpace(strings.TrimSuffix(name, "(default)"))
		name = strings.TrimSpace(strings.TrimSuffix(name, "(current)"))
		ms = append(ms, catalog.Model{ID: m[1], Name: name, Context: Context(m[1], name)})
	}
	return ms
}

// DefaultContext is the context Cursor gives a model it doesn't name
// as a 1M one.
const DefaultContext = 200_000

var (
	cursorMillion = lazyre.New(`\b(\d+)M\b`)
	cursorVariant = lazyre.New(`-(fast|none|low|medium|high|xhigh|extra-high|max|thinking)$`)
)

// Context is how much of a conversation Cursor lets a model hold. Its
// ids ("claude-opus-5-5-high-fast") are its own, so no catalog knows them,
// and an agent given none took every Cursor model for its own default: a
// 1M one compacted at a fifth of it, and a 200K one — Cursor's own, where
// the name doesn't say 1M — was sent more than Cursor keeps. The name says
// which is which ("Claude Opus 5.5 1M"); under it, a model known to hold
// less keeps its own.
func Context(id, name string) int {
	if m := cursorMillion.FindStringSubmatch(name); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n * 1_000_000
	}
	base := strings.TrimPrefix(id, "cursor-")
	for {
		b := cursorVariant.ReplaceAllString(base, "")
		if b == base {
			break
		}
		base = b
	}
	if base == "auto" { // Cursor's pick, not a model of that name
		return DefaultContext
	}
	if n := catalog.ContextOf(base); n > 0 && n < DefaultContext {
		return n
	}
	return DefaultContext
}

// WithContexts fills in a saved list's contexts, fetched before
// magpie kept them.
func WithContexts(ms []catalog.Model) []catalog.Model {
	out := slices.Clone(ms)
	for i, m := range out {
		if m.Context == 0 {
			out[i].Context = Context(m.ID, m.Name)
		}
	}
	return out
}

var LoginURL = lazyre.New(`https://\S+`)

// LinkWhole says a link from `cursor-agent login` carries what
// cursor.com/loginDeepControl signs in with: a link cut short where the
// CLI broke its line (#261: "https://cursor.com/loginDeepControl?") gets
// "This sign-in link is incomplete or has expired" from the page.
func LinkWhole(link string) bool {
	u, err := url.Parse(link)
	if err != nil {
		return false
	}
	q := u.Query()
	// The CLI may wrap after the UUID, with the remaining login parameters
	// arriving in another pipe write. Credentials alone do not finish its URL.
	return q.Get("challenge") != "" && loginUUID.MatchString(q.Get("uuid")) &&
		q.Get("mode") == "login" && q.Get("redirectTarget") == "cli" &&
		(q.Get("supportsSelectedTeamLogin") == "true" || q.Get("supportsSelectedTeamLogin") == "false")
}

var loginUUID = lazyre.New(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// VersionFallback is the CLI version said when no install names one.
const VersionFallback = "2026.09.23-86fc751"

var versionRe = lazyre.New(`^\d{4}\.\d{2}\.\d{2}-[0-9a-f]+$`)

// ClientVersion is the cursor-agent the API is told it is talking
// to, "cli-<version>": the installed one, as the API turns away a version
// it no longer supports.
func ClientVersion() string {
	v := ""
	if p := Executable(); p != "" {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			if d := filepath.Base(filepath.Dir(real)); versionRe.MatchString(d) {
				v = d
			}
		}
	}
	if v == "" {
		home, _ := os.UserHomeDir()
		dirs := []string{cursorRoot(), filepath.Join(home, ".local", "share", "cursor-agent", "versions")}
		if runtime.GOOS == "windows" {
			dirs = append(dirs, filepath.Join(appdir.Getenv("LOCALAPPDATA"), "cursor-agent", "versions"))
		}
		for _, dir := range dirs {
			es, _ := os.ReadDir(dir)
			for _, e := range es {
				if n := e.Name(); e.IsDir() && versionRe.MatchString(n) && n > v {
					v = n
				}
			}
		}
	}
	if v == "" {
		v = VersionFallback
	}
	return "cli-" + v
}

// TokenExpiry is when a JWT runs out, zero when it doesn't say.
func TokenExpiry(tok string) time.Time {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return time.Time{}
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return time.Time{}
	}
	var c struct {
		Exp int64 `json:"exp"`
	}
	if json.Unmarshal(b, &c) != nil || c.Exp == 0 {
		return time.Time{}
	}
	return time.Unix(c.Exp, 0)
}

var Refresh sync.Mutex
