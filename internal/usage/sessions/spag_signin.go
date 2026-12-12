package sessions

import (
	"os"
	"path/filepath"

	"github.com/yetone/magpie/internal/usage/sessions/agy"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// OnAgyOwnSignIn is whether agent's conversation session, read from this
// computer's files, ran on agy's own sign-in: the keyring entry agy and
// the Antigravity app read, which magpie's switch of agy's account writes
// (provider.AgySwitches). It does for a conversation in agy's own folder
// (AgyDir, brain/<id>) and in the stable Antigravity app's
// (AntigravityAppDir, conversations/<id>.db). A T3 Code profile's runs
// on its instance's own sign-in, and an Insiders app's, a WSL distro's
// or another computer's isn't on this keyring either, so none of those
// is; nor is one a look at its folder fails for.
func OnAgyOwnSignIn(agent, session string) bool {
	if !store.SafeID.MatchString(session) {
		return false
	}
	switch agent {
	case "agy":
		fi, err := os.Stat(filepath.Join(agy.Dir(), "brain", session))
		return err == nil && fi.IsDir()
	case "antigravity":
		fi, err := os.Stat(filepath.Join(agy.Conversations(), session+".db"))
		return err == nil && fi.Mode().IsRegular()
	}
	return false
}
