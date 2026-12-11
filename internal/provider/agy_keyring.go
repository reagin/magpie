package provider

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/yetone/magpie/internal/provider/antigravity"
)

// agyKeyringHere is agy's sign-in store on this computer; a var so tests
// put a stand-in in its place and never reach the real one.
var agyKeyringHere = agySystemKeyring

func agySystemKeyring() (antigravity.Keyring, error) {
	for _, k := range antigravity.EnvSignIns {
		if os.Getenv(k) != "" {
			return nil, fmt.Errorf("agy signs in with %s here, not with an account in the keyring", k)
		}
	}
	switch runtime.GOOS {
	case "windows":
		return agyWinCredential{}, nil
	case "linux":
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		if antigravity.LinuxUsesFile() {
			return agyFileStore{path: antigravity.TokenFile(home)}, nil
		}
		p, err := exec.LookPath("secret-tool")
		if err != nil {
			return nil, errors.New("magpie needs secret-tool (libsecret-tools) to switch agy's account here")
		}
		return antigravity.SecretTool{Path: p}, nil
	}
	return nil, fmt.Errorf("magpie doesn't switch agy's account on %s", runtime.GOOS)
}

// agyFileStore is agy's file sign-in, replaced whole by a rename.
type agyFileStore struct{ path string }

func (f agyFileStore) Where() string { return f.path }

func (f agyFileStore) Read() (string, error) {
	b, err := os.ReadFile(f.path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", antigravity.ErrAgyNoEntry
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

func (f agyFileStore) Write(value string) error {
	return writePrivateQuiet(f.path, []byte(value))
}

// agyWinCredential is Credential Manager's generic credential
// "gemini:antigravity", its blob the value's bytes as they are.
type agyWinCredential struct{}

func (agyWinCredential) Where() string { return "Windows' Credential Manager" }

func (agyWinCredential) Read() (string, error) {
	b, err := agyCredRead(antigravity.KeyService + ":" + antigravity.KeyUser)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

func (agyWinCredential) Write(value string) error {
	return agyCredWrite(antigravity.KeyService+":"+antigravity.KeyUser, antigravity.KeyUser, []byte(value))
}
