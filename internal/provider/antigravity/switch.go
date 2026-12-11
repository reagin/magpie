package antigravity

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/settings"
)

// BusyWindow is how recently a conversation written to counts as a
// turn under way.
var BusyWindow = time.Minute

var HomeIDRe = lazyre.New(`^[a-z0-9]{8,32}$`)

// AccountHome is the home of the agy-cli account whose sign-in names
// id (the plugin's account.mjs homeOf), "" when id isn't one.
func AccountHome(id string) string {
	if !HomeIDRe.MatchString(id) {
		return ""
	}
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		base = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(base, "magpie-agy-bridge", "accounts", id)
}

// Stored is a sign-in as agy stores it, decoded.
type Stored struct {
	Token map[string]any `json:"token"`
	Email string         `json:"id_token_email"`
	// IDToken names the account where id_token_email isn't kept: agy's
	// own sign-in and the Antigravity app's hold auth_method, id_token and
	// token only (AnonymXXX, #8372)
	IDToken string `json:"id_token"`
}

func (s Stored) RefreshToken() string { r, _ := s.Token["refresh_token"].(string); return r }

// Expiry is when the access token ends, zero when it doesn't say.
func (s Stored) Expiry() time.Time {
	v, _ := s.Token["expiry"].(string)
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil || t.Year() < 2 {
		return time.Time{}
	}
	return t
}

// TurnUnderWay is a conversation agy (in the user's home, or in one
// of homes) or the Antigravity app wrote to within BusyWindow, "" for
// none (TurnWithin).
func TurnUnderWay(homes ...string) string { return TurnWithin(BusyWindow, homes...) }

// TurnWithin is a conversation written to within window, "" for none.
// agy and the app keep each conversation in an SQLite database in WAL
// mode, so a turn's steps are written to its -wal, which holds them until
// the last connection closes it: a -wal with something in it, written to
// within window, is a turn under way. Neither of the others is one. The
// .db itself is written as the last connection closes (its checkpoint),
// so it is new right after agy or the app quits; and a read-only open of
// a database closed that way, magpie's own reading of the conversation
// for Sessions and Usage among them (OpenReadOnly), makes an empty -wal
// (and a -shm) where there was none, so an empty one is new each time a
// conversation is read. Both counted before, and refused a switch as "in
// the middle of a turn" with agy and the app idle or quit
// (jimlee0824v2 on X). A folder that can't be read tells nothing either
// way.
func TurnWithin(window time.Duration, homes ...string) string {
	if h, err := os.UserHomeDir(); err == nil {
		homes = append([]string{h}, homes...)
	}
	since := time.Now().Add(-window)
	for _, h := range homes {
		for _, app := range []string{"antigravity", "antigravity-insiders", "antigravity-cli"} {
			dir := filepath.Join(h, ".gemini", app, "conversations")
			es, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			for _, e := range es {
				n := e.Name()
				if !strings.HasSuffix(n, ".db-wal") {
					continue
				}
				if fi, err := e.Info(); err == nil && fi.Size() > 0 && fi.ModTime().After(since) {
					return filepath.Join(dir, n)
				}
			}
		}
	}
	return ""
}

// AgyTurnError is a switch of agy's sign-in held back by a turn under
// way (TurnUnderWay): File is the conversation written to. The GUI
// says it in the reader's language (code agy_turn).
type AgyTurnError struct{ File string }

func (e *AgyTurnError) Error() string {
	return "agy or the Antigravity app is in the middle of a turn; switch once it has finished"
}

// BackupPath keeps what the keyring held before magpie last switched
// agy's account: the JSON as agy stores it, readable by the user alone.
func BackupPath() string { return filepath.Join(settings.Dir(), "agy-keyring-backup.json") }

// SwitchedPath has the time magpie last switched agy's account.
func SwitchedPath() string { return filepath.Join(settings.Dir(), "agy-switched-at") }

// AgySwitchedAt is when magpie last switched agy's account, zero for
// never: the Antigravity app started before it is still on the account
// it had (agent.AppBehind).
func AgySwitchedAt() time.Time {
	b, err := os.ReadFile(SwitchedPath())
	if err != nil {
		return time.Time{}
	}
	t, _ := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(b)))
	return t
}

// OnHeld is AgyOn's last reading, kept a while: the GUI's provider
// list asks for it on every poll, and on macOS each read runs `security`.
// A switch forgets it (ForgetAgyOn), so a switch made in magpie shows at
// once; one made outside magpie shows within OnFor.
var OnHeld struct {
	sync.Mutex
	At        time.Time
	On, Where string
	Err       error
	// gen counts ForgetAgyOn: a read begun before a switch isn't kept
	// over it
	Gen int
}

const OnFor = 15 * time.Second

func ForgetAgyOn() {
	OnHeld.Lock()
	OnHeld.At = time.Time{}
	OnHeld.Gen++
	OnHeld.Unlock()
}

// AgySignIn is the account agy and the Antigravity app are signed in to,
// beside agy-cli's accounts in magpie (MarkAgyOn): On it, Picked magpie's
// own pick when that is another account (agy was signed in outside
// magpie), Unread why it couldn't be read. All "" with Only switch agy's
// sign-in off, or nothing stored.
type AgySignIn struct {
	On     string `json:"agyOn,omitempty"`
	Picked string `json:"agyPicked,omitempty"`
	Unread string `json:"agyUnread,omitempty"`
}

// AuthOf is an agy-cli sign-in in plugin-auth.json: the email it is
// named by and its home's id ("" for agy's own).
func AuthOf(raw json.RawMessage) (email, homeID string) {
	var a struct {
		Metadata struct {
			Email   string `json:"email"`
			AgyHome string `json:"agyHome"`
		} `json:"metadata"`
	}
	_ = json.Unmarshal(raw, &a)
	return a.Metadata.Email, a.Metadata.AgyHome
}

func CLIKey(k string) bool { return k == AgyCLIID || strings.HasPrefix(k, AgyCLIID+"#") }

// KeptID is the home the agy-cli plugin keeps an account of agy's
// own in once agy holds another (signin.mjs keptHome): "own" and the
// first 24 hex digits of its email's SHA-256, trimmed and lower-cased.
func KeptID(email string) string {
	e := strings.ToLower(strings.TrimSpace(email))
	if e == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(e))
	return "own" + hex.EncodeToString(sum[:])[:24]
}

// NewHomeID is a new account home's id, as the plugin makes one
// (account.mjs newHome): 8 random bytes in hex.
func NewHomeID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Slot is a new sign-in's slot, as the plugin host names one: six
// letters or digits.
func Slot() string {
	const abc = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 6)
	for i := range b {
		n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(abc))))
		b[i] = abc[n.Int64()]
	}
	return string(b)
}
