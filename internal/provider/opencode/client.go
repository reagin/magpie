package opencode

import (
	"cmp"
	"container/list"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// OpenCodeVersion is the oldest OpenCode release magpie says it is to
// OpenCode's gateway: 2.4.4, npm's latest @opencode/cli on 2026-12-02, and
// at least 2.4.3, the first to gzip its requests to OpenCode's gateway
// (OpenCodeCompressed), so a request never says a version that wouldn't
// send what it sends.
// Since 2026-10-26 Zen's free tier answers 429 FreeUsageLimitError ("Free
// models work in OpenCode") to OpenCode 1.19.0's User-Agent whatever the
// request says (#3491). A fixed version goes stale as OpenCode updates
// itself, so the one sent is what OpenCode's own updater says is latest
// (openCodeLatest), never older than this.
const OpenCodeVersion = "2.4.4"

// OpenCodeUserAgent is the User-Agent OpenCode sends on every protocol,
// opencode/${channel}/${version}/${name} (packages/core/src/app.ts), as
// @opencode/cli 2.4.4 sent it to Zen on 2026-12-02:
// opencode/latest/2.4.4/cli.
func OpenCodeUserAgent() string {
	return "opencode/latest/" + openCodeLatest() + "/cli"
}

// VersionURL is OpenCode's updater, which answers
// {"version":"x.y.z"} for its npm channel.
var VersionURL = openCodeUpdater

const openCodeUpdater = "https://opencode.ai/update/api/latest/cli/npm"

// VersionEvery is how often the updater is asked again.
const VersionEvery = 6 * time.Hour

var LatestSeen struct {
	sync.Mutex
	V      string    // the latest read, "" before one is
	At     time.Time // when it was last asked
	Asking bool
}

// openCodeLatest is the OpenCode version to send: the updater's latest
// as last read, or OpenCodeVersion. The updater is asked in the
// background at most every VersionEvery, never from a test
// binary unless a test points VersionURL at a fake.
func openCodeLatest() string {
	LatestSeen.Lock()
	defer LatestSeen.Unlock()
	v := cmp.Or(LatestSeen.V, OpenCodeVersion)
	u := VersionURL
	if LatestSeen.Asking || time.Since(LatestSeen.At) < VersionEvery || testing.Testing() && u == openCodeUpdater {
		return v
	}
	LatestSeen.Asking = true
	go func() {
		found := AskVersion(u, v)
		LatestSeen.Lock()
		if found != "" {
			LatestSeen.V = found
		}
		LatestSeen.At, LatestSeen.Asking = time.Now(), false
		LatestSeen.Unlock()
	}()
	return v
}

var openCodeVersionRe = lazyre.New(`^\d{1,4}\.\d{1,4}\.\d{1,6}$`)

// AskVersion is the latest version u says, or "" when it can't be
// read, isn't a release version or is older than OpenCodeVersion (a stale
// mirror). Asked as the zen-free plugin asks it: 3s, no redirect.
func AskVersion(u, current string) string {
	c := &http.Client{
		Timeout:       3 * time.Second,
		Transport:     http.DefaultClient.Transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirected") },
	}
	res, err := c.Get(u + "?current=" + url.QueryEscape(current))
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return ""
	}
	var got struct {
		Version any `json:"version"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&got) != nil {
		return ""
	}
	v, _ := got.Version.(string)
	if !openCodeVersionRe.MatchString(v) || !openCodeAtLeast(v, OpenCodeVersion) {
		return ""
	}
	return v
}

// openCodeAtLeast says whether version a is b or later.
func openCodeAtLeast(a, b string) bool {
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := range 3 {
		m, _ := strconv.Atoi(x[i])
		n, _ := strconv.Atoi(y[i])
		if m != n {
			return m > n
		}
	}
	return true
}

// OpenCodeAnonymousKey is the key OpenCode asks Zen with when no one is
// signed in to it, which Zen's free models answer.
const OpenCodeAnonymousKey = "public"

// OpenCodeURL says whether u is at OpenCode's gateway (Zen, Go or the
// inference API): opencode.ai or a name under it, whatever port the URL
// gives. What goes there is judged by the URL it goes to, not by the
// provider's first base (IsOpenCode), so a custom provider whose URL
// names a port, or one with only some of its endpoints there, is asked
// as OpenCode asks too.
func OpenCodeURL(u string) bool {
	pu, err := url.Parse(strings.TrimSpace(u))
	return err == nil && Host(pu.Hostname())
}

// Host says whether h (no port) is one of OpenCode's names.
func Host(h string) bool {
	h = strings.TrimSuffix(strings.ToLower(h), ".")
	return h == "opencode.ai" || strings.HasSuffix(h, ".opencode.ai")
}

// ZenFreeModel says model is one of Zen's free models: its id ends in -free,
// or it is one of openCodeFreeIDs, or models.dev's opencode prices it at
// nothing.
func ZenFreeModel(model string) bool {
	if strings.HasSuffix(model, "-free") || openCodeFreeIDs[model] {
		return true
	}
	pr, ok := catalog.PriceOf("opencode", model)
	return ok && pr.Input == 0 && pr.Output == 0
}

// openCodeFreeIDs are Zen's free models whose ids don't end in -free.
var openCodeFreeIDs = map[string]bool{"big-pickle": true, "grok-code": true}

// OpenCodeTools are the tools OpenCode 2.4.4 offers a model, by name and
// in its order (shell, not 1.x's bash), as it sent them to Zen on
// 2026-12-02 (testdata/opencode-2.4.4-chat.json). Zen's free tier wants
// OpenCode's tools offered: 2.2.5 offered five, 2.4.4 offers twelve.
var OpenCodeTools = []string{"edit", "glob", "grep", "question", "read", "shell", "skill", "subagent", "webfetch", "websearch", "write", "execute"}

// OpenCodeToolSchemas are the parameters OpenCode 2.4.4 gives its tools,
// as it sent them to Zen (testdata/opencode-2.4.4-chat.json). Zen's free
// tier answers 403 FreeTierError to one offered with no parameters.
var OpenCodeToolSchemas = map[string]string{
	"edit":      `{"type":"object","properties":{"path":{"type":"string","description":"File to edit"},"oldString":{"type":"string","description":"Exact text to find and replace"},"newString":{"type":"string","description":"Text to replace oldString with (must differ from oldString)"},"replaceAll":{"type":"boolean","description":"Whether to replace every occurrence of oldString. When false, oldString must match exactly once. Defaults to false."}},"required":["path","oldString","newString"],"additionalProperties":false}`,
	"glob":      `{"type":"object","properties":{"pattern":{"type":"string","description":"Glob pattern to match files against"},"path":{"type":"string","description":"Directory to search. Defaults to the current working directory."},"hidden":{"type":"boolean","description":"Include hidden files and directories (default: false)."},"limit":{"type":"integer","exclusiveMinimum":0,"description":"Maximum number of matching files to return (default: 100)"}},"required":["pattern"],"additionalProperties":false}`,
	"grep":      `{"type":"object","properties":{"pattern":{"type":"string","minLength":1,"description":"Regular expression or literal text to match in file contents."},"path":{"type":"string","description":"File or directory to search. Defaults to the current working directory."},"include":{"type":"string","description":"Glob pattern to filter files (for example, \"*.js\" or \"*.{ts,tsx}\")"},"literal":{"type":"boolean","description":"Treat ` + "`" + `pattern` + "`" + ` as exact text instead of a regular expression (default: false)."},"caseSensitive":{"type":"boolean","description":"Use case-sensitive matching (default: true)."},"limit":{"type":"integer","exclusiveMinimum":0,"description":"Maximum number of matching lines to return (default: 100)"}},"required":["pattern"],"additionalProperties":false}`,
	"question":  `{"type":"object","properties":{"questions":{"type":"array","items":{"type":"object","properties":{"question":{"type":"string","description":"Complete question"},"header":{"type":"string","description":"Very short label (max 30 chars)"},"options":{"type":"array","items":{"type":"object","properties":{"label":{"type":"string","description":"Display text (1-5 words, concise)"},"description":{"type":"string","description":"Explanation of choice"}},"required":["label","description"],"additionalProperties":false},"description":"Available choices"},"multiple":{"type":"boolean"}},"required":["question","header","options"],"additionalProperties":false},"minItems":1,"description":"Questions to ask"}},"required":["questions"],"additionalProperties":false}`,
	"read":      `{"type":"object","properties":{"path":{"type":"string","description":"File or directory to read"},"offset":{"type":"integer","description":"The line or directory entry to start reading from (1-based)"},"limit":{"type":"integer","minimum":0,"description":"The maximum number of lines or directory entries to read (defaults to and capped at 2000)"}},"required":["path"],"additionalProperties":false}`,
	"shell":     `{"type":"object","properties":{"command":{"type":"string","description":"Shell command string to execute"},"workdir":{"type":"string","description":"Working directory to execute the command in. Defaults to the current working directory. When possible, avoid changing directories in the command and set the working directory here instead."},"timeout":{"type":"integer","minimum":0,"description":"Optional timeout in milliseconds (default 120000). When it expires, a foreground command moves to the background and a background command is stopped."},"background":{"type":"boolean","description":"Run the command in the background and return immediately (useful for dev servers and long-running builds). You do not need to use '&' at the end of the command when using this parameter. You will be notified when it completes. DO NOT poll for completion."}},"required":["command"],"additionalProperties":false}`,
	"skill":     `{"type":"object","properties":{"id":{"type":"string","description":"The ID of an available skill or a skill explicitly referenced by the user"}},"required":["id"],"additionalProperties":false}`,
	"subagent":  `{"type":"object","properties":{"agent":{"type":"string","description":"The type of specialized agent to use for this task. If the user asks for a subagent by a name that is not one of the available subagents, they most likely mean a model: pick a suitable agent and pass the name through the model parameter instead."},"description":{"type":"string","description":"A short 3-5 word label for the task, displayed to the user"},"prompt":{"type":"string","description":"The task for the subagent to perform"},"model":{"type":"string","description":"NEVER set this unless the user explicitly asks for a particular model or variant. It must be a chat model; image and decision models can't run subagents. The value is written as \"providerID/modelID\", or \"providerID/modelID#variant\" to include a variant. Do not guess the ID: look the model up with the models tool, filtering to your own provider first."},"sessionID":{"type":"string","pattern":"^ses","description":"Send a follow-up to an existing subagent, running or finished. Omit to start a new one."}},"required":["agent","description","prompt"],"additionalProperties":false}`,
	"webfetch":  `{"type":"object","properties":{"url":{"type":"string","description":"The HTTP or HTTPS URL to fetch content from"},"format":{"type":"string","enum":["text","markdown","html"],"description":"The format to return the content in. Defaults to markdown."},"timeout":{"type":"number","exclusiveMinimum":0,"maximum":120,"description":"Optional timeout in seconds (maximum: 120)"}},"required":["url"],"additionalProperties":false}`,
	"websearch": `{"type":"object","properties":{"query":{"type":"string","description":"Websearch query"}},"required":["query"],"additionalProperties":false}`,
	"write":     `{"type":"object","properties":{"path":{"type":"string","description":"Path to the file to write to"},"content":{"type":"string","description":"Content to write to the file"}},"required":["path","content"],"additionalProperties":false}`,
	"execute":   `{"type":"object","properties":{"code":{"type":"string"}},"required":["code"],"additionalProperties":false}`,
}

// OpenCodeStub describes a tool offered only for Zen's free tier to see,
// which the client doesn't have.
const OpenCodeStub = "Not available in this session. Never call this tool."

// openCodeHasEnvironment matches OpenCode's environment block: <env>, a
// Working directory: line and </env>.
var openCodeHasEnvironment = lazyre.New(`<env>[\s\S]*Working directory:[\s\S]*</env>`)

// OpenCodeHasEnvironment says whether a system prompt already carries
// OpenCode's environment block, as OpenCode's own does.
func OpenCodeHasEnvironment(system string) bool {
	return openCodeHasEnvironment.MatchString(system)
}

// OpenCodeEnvironment is OpenCode 2.4.4's environment block, word for word
// (packages/core/src/instructions/builtins.ts, as 2.2.5 sent it to Zen on
// 2026-11-01 and 2.4.4 on 2026-12-02), said for dir, the home folder when "". Zen's free tier
// serves a request as OpenCode's own only when a system message carries
// one; without it a request gets a small allowance a day, then 429
// FreeUsageLimitError ("Free models work in OpenCode"), and fixed text in
// it that only magpie would send (a directory "unknown") is a fingerprint.
func OpenCodeEnvironment(dir string) string {
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	local := openCodeLocalDir(dir)
	root, _, isRepo := openCodeRepository(local)
	workspace := dir
	if isRepo && root != local {
		workspace = root
	}
	git := "no"
	if isRepo {
		git = "yes"
	}
	platform := runtime.GOOS
	if platform == "windows" {
		platform = "win32"
	}
	tmp := os.TempDir()
	if real, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = real
	}
	return strings.Join([]string{
		"Here is some useful information about the environment you are running in:",
		"<env>",
		"  Working directory: " + dir,
		"  Workspace root folder: " + workspace,
		"  Is directory a git repo: " + git,
		"  Platform: " + platform,
		"  Prefer " + filepath.Join(tmp, "opencode") + " over generic system temporary directories such as /tmp; it is pre-created and approved for external access.",
		"</env>",
	}, "\n")
}

// OpenCodeProject is OpenCode's project id for dir (packages/core/src/
// project.ts), the home folder when "": in a git repository with a remote,
// sha1 of git-remote:host/path; anywhere else sha1 of directory: and the
// repository's root, or dir. A repository with no remote, which OpenCode
// names by its root commit, is named by its folder, as the zen-free plugin
// names it: the same shape, and no git to run.
func OpenCodeProject(dir string) string {
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	local := openCodeLocalDir(dir)
	root, remote, isRepo := openCodeRepository(local)
	var key string
	switch {
	case remote != "":
		key = "git-remote:" + remote
	case isRepo:
		key = "directory:" + root
	default:
		key = "directory:" + local
	}
	sum := sha1.Sum([]byte(key))
	return hex.EncodeToString(sum[:])
}

// openCodeLocalDir is dir with ~ for the home folder and its links
// resolved, as far as they resolve.
func openCodeLocalDir(dir string) string {
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		home, _ := os.UserHomeDir()
		dir = home + dir[1:]
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	return dir
}

var (
	openCodeRemoteRe = lazyre.New(`(?m)^\s*\[remote\s+"([^"]+)"\]([^\[]*)`)
	openCodeURLRe    = lazyre.New(`(?m)^\s*url\s*=\s*(.+)$`)
	openCodeGitdirRe = lazyre.New(`(?m)^gitdir:\s*(.+)$`)
	openCodeSchemeRe = lazyre.New(`(?i)^[a-z][a-z0-9+.-]*://`)
	openCodeSCPRe    = lazyre.New(`^([^@/:]+@)?([^/:]+):(.+)$`)
	openCodeDotGitRe = lazyre.New(`\.git/?$`)
)

// openCodeRepository is the git repository dir is in, as OpenCode finds
// it: the nearest .git up from dir (a worktree's file naming its gitdir
// and that one's commondir), its root, and the remote OpenCode names it by
// (origin, else the first one listed) as host/path, "" when none.
func openCodeRepository(dir string) (root, remote string, ok bool) {
	for d := dir; ; {
		dotGit := filepath.Join(d, ".git")
		if fi, err := os.Stat(dotGit); err == nil {
			common := dotGit
			if !fi.IsDir() {
				b, err := os.ReadFile(dotGit)
				if err != nil {
					return d, "", true
				}
				m := openCodeGitdirRe.FindStringSubmatch(string(b))
				if m == nil || strings.TrimSpace(m[1]) == "" {
					return "", "", false
				}
				own := strings.TrimSpace(m[1])
				if !filepath.IsAbs(own) {
					own = filepath.Join(d, own)
				}
				common = own
				if c, err := os.ReadFile(filepath.Join(own, "commondir")); err == nil {
					shared := strings.TrimSpace(string(c))
					if !filepath.IsAbs(shared) {
						shared = filepath.Join(own, shared)
					}
					common = shared
				}
			}
			config, err := os.ReadFile(filepath.Join(common, "config"))
			if err != nil {
				return d, "", true
			}
			var first, origin string
			for i, m := range openCodeRemoteRe.FindAllStringSubmatch(string(config), -1) {
				var u string
				if um := openCodeURLRe.FindStringSubmatch(m[2]); um != nil {
					u = um[1]
				}
				if i == 0 {
					first = u
				}
				if m[1] == "origin" {
					origin = u
					break
				}
			}
			u := first
			if origin != "" || openCodeRemoteRe.MatchString(string(config)) && strings.Contains(string(config), `"origin"`) {
				u = origin
			}
			return d, openCodeRemotePath(u), true
		}
		up := filepath.Dir(d)
		if up == d {
			return "", "", false
		}
		d = up
	}
}

// openCodeRemotePath is a remote's URL as OpenCode names a project by it:
// host/path, the host lowercased, without .git; "" for a file: URL or one
// it can't read.
func openCodeRemotePath(value string) string {
	in := strings.TrimSpace(value)
	if in == "" {
		return ""
	}
	parts := func(host, name string) string {
		p := strings.TrimLeft(name, "/")
		p = openCodeDotGitRe.ReplaceAllString(p, "")
		p = strings.TrimRight(p, "/")
		if host == "" || p == "" {
			return ""
		}
		return strings.ToLower(host) + "/" + p
	}
	if openCodeSchemeRe.MatchString(in) {
		u, err := url.Parse(in)
		if err != nil || strings.EqualFold(u.Scheme, "file") {
			return ""
		}
		return parts(u.Hostname(), u.EscapedPath())
	}
	if m := openCodeSCPRe.FindStringSubmatch(in); m != nil {
		return parts(m[2], m[3])
	}
	return ""
}

// Traces is the trace each session's requests are in, the last
// Keep sessions'.
var Traces = struct {
	sync.Mutex
	Of    map[string]*list.Element // session → its element in order
	Order *list.List               // of Kept (seed: session, id: trace)
}{Of: map[string]*list.Element{}, Order: list.New()}

var IDRe = lazyre.New(`^[a-z]{3}_[0-9a-f]{12}[0-9A-Za-z]{14}$`)

const Base62 = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// IDs is the clock and counter ids are made with, and the session
// id made for each conversation.
var IDs = struct {
	sync.Mutex
	Last, Counter int64
	Sessions      map[string]*list.Element // seed → its element in order
	Order         *list.List               // of Kept, the least recently used first
}{Sessions: map[string]*list.Element{}, Order: list.New()}

type Kept struct{ Seed, Id string }

// Keep is how many conversations' session ids are kept.
const Keep = 1000

// RealSession says whether id is a session id OpenCode could have
// made: of its shape, with a small count in its low 12 bits (inverted).
// Zen's free tier answers 403 FreeTierError to one that isn't, a hash cut
// to the same shape among them (c9cu on Discord).
func RealSession(id string) bool {
	if !strings.HasPrefix(id, "ses_") || !IDRe.MatchString(id) {
		return false
	}
	low, err := strconv.ParseUint(id[13:16], 16, 16)
	return err == nil && 0xfff-low < 16
}
