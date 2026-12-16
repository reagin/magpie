package gateway

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/provider"
)

// revokedBody is what the ChatGPT backend answered a request on a revoked
// sign-in with (ysicing, #1793).
const revokedBody = `{"error":{"message":"Encountered invalidated oauth token for user, failing request","type":null,"code":"token_revoked","param":null},"status":401}`

// A Codex whose ChatGPT sign-in was revoked asks for its model list beside
// it (jjt on Discord, #4308). The backend's 401 went to Codex, whose one
// refresh fails for good for such a sign-in, and Codex kept its bundled
// list: none of magpie's models until the user signed in again. Now the
// list is Codex's last of its own and magpie's. A 401 that says the token
// expired is still Codex's to refresh, and a sign-in made again has the
// backend's list on the next ask: nothing of the revoked one is kept.
func TestCodexModelListRevokedSignIn(t *testing.T) {
	setup(t, provider.Chat, &fake{t: t})
	forgetCodexLists(t)
	var say atomic.Value
	say.Store("revoked")
	chatgpt(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch say.Load() {
		case "revoked":
			w.WriteHeader(401)
			io.WriteString(w, revokedBody)
		case "expired":
			w.WriteHeader(401)
			io.WriteString(w, `{"error":{"message":"Provided authentication token is expired. Please try refreshing it.","code":"token_expired"},"status":401}`)
		default:
			io.WriteString(w, `{"models":[{"slug":"gpt-new","priority":1}]}`)
		}
	})
	home, _ := os.UserHomeDir()
	os.MkdirAll(filepath.Join(home, ".codex"), 0o755)
	os.WriteFile(filepath.Join(home, ".codex", "models_cache.json"),
		[]byte(`{"etag":"\"v1\"","models":[{"slug":"gpt-5.5","priority":1,"base_instructions":"x"}]}`), 0o644)
	was := codex.ListFor
	codex.ListFor = time.Nanosecond
	t.Cleanup(func() { codex.ListFor = was })
	h := serverOf(t).Handler()

	if code, has := codexListAsk(h); code != 200 || !has["fake/m1"] || !has["gpt-5.5"] {
		t.Fatalf("revoked sign-in: %d %v, want 200 with magpie's models and Codex's last list", code, has)
	}
	codex.Lists.Asking.Wait()

	say.Store("expired")
	if code, _ := codexListAsk(h); code != 401 {
		t.Fatalf("expired token: %d, want the backend's 401 for Codex to refresh", code)
	}
	codex.Lists.Asking.Wait()

	say.Store("ok")
	if code, has := codexListAsk(h); code != 200 || !has["gpt-new"] || !has["fake/m1"] {
		t.Fatalf("signed in again: %d %v, want the backend's list with magpie's", code, has)
	}
}
