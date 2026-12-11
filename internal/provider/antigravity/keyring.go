package antigravity

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/platform/proc"
)

// agy keeps its own Google sign-in where go-keyring puts it: one entry,
// service "gemini" and user "antigravity", in the system's keyring. The
// Antigravity app (2.x) reads the same entry, so whichever account is in
// it is the account both are signed in to. The value is JSON
// ({"token":{access_token,refresh_token,expiry,…},"auth_method":"consumer",
// "id_token_email":…}): on Windows the credential's bytes, on Linux the
// Secret Service's item as it is. Where agy has no keyring to use (WSL, a
// Linux with no D-Bus session) it keeps the same JSON in a file instead,
// .gemini/antigravity-cli/antigravity-oauth-token under its home.
//
// magpie writes it only to switch agy to another of its accounts
// (agy_switch.go, Provider.SwitchOnly), and only in place: Windows'
// credential is written over by CredWriteW; Linux' item is stored over by
// secret-tool, the file replaced by a rename.
const (
	KeyService = "gemini"
	KeyUser    = "antigravity"
)

// Keyring is agy's own sign-in where this computer keeps it. Read
// answers the JSON, ErrAgyNoEntry when there is none; any other error
// means it couldn't be read, which says nothing of what is there.
type Keyring interface {
	Read() (string, error)
	Write(value string) error
	// Where names it for a message: "the Secret Service", a file's path, …
	Where() string
}

var ErrAgyNoEntry = errors.New("agy has no sign-in stored")

// EnvSignIns are what agy signs in with in place of its stored
// sign-in: a Gemini or Google API key, Application Default Credentials,
// Vertex AI. Set, the keyring isn't what agy runs on.
var EnvSignIns = []string{"GEMINI_API_KEY", "GOOGLE_API_KEY", "AGY_ADC_AUTH", "GOOGLE_GENAI_USE_VERTEXAI"}

// LinuxUsesFile says agy keeps its sign-in in its file rather than the
// Secret Service on this Linux: under WSL, or with no D-Bus session.
var LinuxUsesFile = func() bool {
	if os.Getenv("WSL_DISTRO_NAME") != "" || os.Getenv("WSL_INTEROP") != "" {
		return true
	}
	if _, err := os.Stat("/proc/sys/fs/binfmt_misc/WSLInterop"); err == nil {
		return true
	}
	return os.Getenv("DBUS_SESSION_BUS_ADDRESS") == ""
}

// TokenFile is where an agy whose home is home keeps its sign-in when
// it uses no keyring: agy's own under the user's home on such a computer,
// and every account the agy-cli plugin signed in to under that account's
// home (AccountHome).
func TokenFile(home string) string {
	return filepath.Join(home, ".gemini", "antigravity-cli", "antigravity-oauth-token")
}

// agyKeyWait bounds one run of the tool that reads or writes the keyring.
var agyKeyWait = 15 * time.Second

// SecretTool is the Secret Service's item go-keyring keeps, by its
// attributes service and username.
type SecretTool struct{ Path string }

func (SecretTool) Where() string { return "the Secret Service" }

func (s SecretTool) Read() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), agyKeyWait)
	defer cancel()
	cmd := proc.CommandContext(ctx, s.Path, "lookup", "service", KeyService, "username", KeyUser)
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	out, err := cmd.Output()
	var exit *exec.ExitError
	switch {
	case err == nil && len(bytes.TrimSpace(out)) > 0:
		return strings.TrimSpace(string(out)), nil
	// secret-tool exits 1 saying nothing when no item matches; a keyring
	// it couldn't reach it says so
	case errors.As(err, &exit) && exit.ExitCode() == 1 && strings.TrimSpace(errOut.String()) == "" && ctx.Err() == nil:
		return "", ErrAgyNoEntry
	}
	return "", errors.New("the Secret Service didn't give agy's sign-in to magpie")
}

func (s SecretTool) Write(value string) error {
	ctx, cancel := context.WithTimeout(context.Background(), agyKeyWait)
	defer cancel()
	cmd := proc.CommandContext(ctx, s.Path, "store", "--label=Password for '"+KeyUser+"' on '"+KeyService+"'",
		"service", KeyService, "username", KeyUser)
	cmd.Stdin = strings.NewReader(value)
	if err := cmd.Run(); err != nil {
		return errors.New("the Secret Service didn't take agy's sign-in")
	}
	return nil
}
