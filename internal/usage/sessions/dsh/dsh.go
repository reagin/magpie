package dsh

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// Dir is dsh's folder: $DSH_HOME, else ~/.dsh.
func Dir() string {
	if d := appdir.Getenv("DSH_HOME"); d != "" {
		return store.ExpandHome(d)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".dsh")
}

// session.jsonl, session.v3.jsonl.zstd, …
var Name = lazyre.New(`^session(?:\.v(\d+))?\.jsonl(\.zstd)?$`)

// Heads keeps the headers read, by path: a file's never changes.
var (
	Mu    sync.Mutex
	Heads = map[string]store.DshHead{}
)

// SessionDir is the folder dsh keeps a session file's session in, all
// of it that session's own: <sessions>/<project>/<the id, escaped>/, with
// the session's generations and its session.lock. "" when the file isn't
// in the folder its id names, so a delete never takes another's.
func SessionDir(f store.File) string {
	if f.Agent != "dsh" || f.M().SID == "" {
		return ""
	}
	d := filepath.Dir(f.Path)
	if filepath.Base(d) != Segment(f.M().SID) || filepath.Dir(filepath.Dir(d)) != filepath.Join(Dir(), "sessions") {
		return ""
	}
	return d
}

// Segment is a session id as dsh names its folder (encodeSegment in
// dsh-session-persistence-jsonl): A–Z, a–z, 0–9, '.', '_' and '-' kept,
// every other UTF-16 unit ~XXXX, and "." and ".." escaped whole.
func Segment(id string) string {
	switch id {
	case ".":
		return "~002E"
	case "..":
		return "~002E~002E"
	}
	var b strings.Builder
	for _, u := range utf16.Encode([]rune(id)) {
		if u < 0x80 && (u >= 'A' && u <= 'Z' || u >= 'a' && u <= 'z' || u >= '0' && u <= '9' || u == '.' || u == '_' || u == '-') {
			b.WriteByte(byte(u))
		} else {
			fmt.Fprintf(&b, "~%04X", u)
		}
	}
	return b.String()
}

// dshOpen reads a session file's lines, decompressed.
func dshOpen(path string) (io.ReadCloser, error) { return store.OpenLines(path) }

func ReadHead(path string) (store.DshHead, bool) {
	var h store.DshHead
	r, err := dshOpen(path)
	if err != nil {
		return h, false
	}
	defer r.Close()
	b, _ := bufio.NewReaderSize(r, 64<<10).ReadBytes('\n')
	if json.Unmarshal(bytes.TrimSpace(b), &h) != nil || h.Type != "session" || h.ID == "" {
		return h, false
	}
	return h, true
}

// dshResponse is what the vendor's own reply named: the model and provider
// that answered, under a streamed reply's replay state.
type dshResponse struct {
	Model         string `json:"model"`
	Provider      string `json:"provider"`
	ResponseModel string `json:"responseModel"`
	// ResponseID is the id of the reply object the vendor's own response
	// carried, as dsh read it: the same id magpie's gateway wrote on the
	// route that served it (Route.ResponseID)
	ResponseID string `json:"responseId"`
}

// dshReplay is a reply's replay state, where dsh keeps what the vendor's own
// reply named: it is the only place a swapped model shows (the provider
// answered with another).
type dshReplay struct {
	Response dshResponse `json:"response"`
}

// Source is the source of an assistant/message: the model and provider dsh
// was told to use, and, under ReplayState, the replay state's record of the
// response.
type Source struct {
	Model       string    `json:"model"`
	Provider    string    `json:"provider"`
	ReplayState dshReplay `json:"replayState"`
}

// Event is an event line: packed rows of a streamed reply's chunks carry
// neither type nor time of their own and are passed over.
type Event struct {
	Type string `json:"type"`
	Seq  *int64 `json:"seq"`
	Time int64  `json:"time"`
	Data struct {
		Content json.RawMessage `json:"content"`
		Source  struct {
			Kind string `json:"kind"`
			// a skill-invocation's skill
			Name string `json:"name"`
		} `json:"source"`
		// a tool/call's tool and its arguments, a JSON string
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
		Title     string `json:"title"`
		Inherited bool   `json:"inherited"`
		// Messages are a title call's (session/title-llm-request)
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		Message struct {
			Source Source `json:"source"`
		} `json:"message"`
		Usage *struct {
			Input      int `json:"inputTokens"`
			Output     int `json:"outputTokens"`
			CacheRead  int `json:"cacheReadTokens"`
			CacheWrite int `json:"cacheWriteTokens"`
		} `json:"usage"`
	} `json:"data"`
}

// TurnKept is how many of a turn's newest user messages a session keeps
// (TurnConvs), as many as the gateway reads off a request (dshLastConvs):
// the one typed and the runtime context dsh sends after it, and a few more
// for a file whose dsh writes no turn/start.
const TurnKept = 4

var dshWanted = [][]byte{[]byte(`"user/message"`), []byte(`"session/title"`), []byte(`"session/title-llm-request"`), []byte(`"assistant/message"`), []byte(`"session/end-seed"`), []byte(`"tool/call"`), []byte(`"turn/start"`)}

// Skill is the skill a call of dsh's skill tool brings in: its
// arguments are {"name": <skill>}.
func Skill(tool, args string) string {
	if tool != "skill" {
		return ""
	}
	var a struct {
		Name string `json:"name"`
	}
	if json.Unmarshal([]byte(args), &a) != nil {
		return ""
	}
	return a.Name
}

func Want(b []byte) bool {
	for _, w := range dshWanted {
		if bytes.Contains(b, w) {
			return true
		}
	}
	return false
}

// Num is the number an event's key (its first of the name) holds,
// without decoding the rest of it; -1 for none.
func Num(b []byte, key string) int64 {
	i := bytes.Index(b, []byte(`"`+key+`":`))
	if i < 0 {
		return -1
	}
	rest := b[i+len(key)+3:]
	j := 0
	for j < len(rest) && j < 20 && rest[j] >= '0' && rest[j] <= '9' {
		j++
	}
	n, err := strconv.ParseInt(string(rest[:j]), 10, 64)
	if err != nil {
		return -1
	}
	return n
}

// Convs are the conversation ids magpie's gateway gives the requests a
// message starts (gateway's conversationID). dsh sends no session id on
// its chat-completions and messages routes, so the gateway keys each such
// request by the hash of its first user message as sent, and the Context
// page finds the session only through it (Kumo31 on Discord). A message
// of one text part goes out as a plain string, or, as the last user
// message on the messages route, as that part with a cache mark: each
// spelling is hashed. Anything else (an image, several parts) gives none.
// That message is what the user typed, which the gateway hashes alone
// (conversationOpening), without the runtime context dsh sends after it.
func Convs(content json.RawMessage) []string {
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(content, &parts) != nil || len(parts) != 1 || parts[0].Type != "text" || parts[0].Text == "" {
		return nil
	}
	t := jsString(parts[0].Text)
	out := make([]string, 0, 3)
	for _, m := range []string{
		`{"role":"user","content":` + t + `}`,
		`{"role":"user","content":[{"type":"text","text":` + t + `}]}`,
		`{"role":"user","content":[{"type":"text","text":` + t + `,"cache_control":{"type":"ephemeral"}}]}`,
	} {
		sum := sha256.Sum256([]byte(m))
		out = append(out, "magpie-"+hex.EncodeToString(sum[:12]))
	}
	return out
}

// jsString is a string as JavaScript's JSON.stringify writes it, the way
// dsh's requests carry it: unlike encoding/json it leaves <, >, &, U+2028
// and U+2029 as they are.
func jsString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
