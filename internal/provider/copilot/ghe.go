package copilot

import (
	"errors"
	"net/url"
	"strings"

	"github.com/yetone/magpie/internal/platform/lazyre"
)

// gheName is an enterprise's subdomain of ghe.com: one DNS label.
var gheName = lazyre.New(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// CopilotHost is where a Copilot account signs in, from what a user typed
// ("acme.ghe.com", "https://acme.ghe.com/", "github.com"): "" for
// github.com, "<name>.ghe.com" for an enterprise on GHE.com. Nothing else
// is taken, so a GitHub token is never sent to a host of the user's choosing.
func CopilotHost(s string) (string, error) {
	h := strings.ToLower(strings.TrimSpace(s))
	if strings.Contains(h, "://") {
		u, err := url.Parse(h)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.Port() != "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
			return "", errors.New("not a GitHub host: " + strings.TrimSpace(s))
		}
		h = u.Hostname()
	}
	h = strings.TrimSuffix(h, "/")
	if h == "" || h == "github.com" || h == "www.github.com" {
		return "", nil
	}
	if name, ok := strings.CutSuffix(h, ".ghe.com"); ok && gheName.MatchString(name) {
		return h, nil
	}
	return "", errors.New("Copilot signs in on github.com or an enterprise's <name>.ghe.com, not " + strings.TrimSpace(s))
}

// GHEOrigin is https://[sub.]host; a var so tests can point an
// enterprise's hosts elsewhere.
var GHEOrigin = func(host, sub string) string {
	if sub == "" {
		return "https://" + host
	}
	return "https://" + sub + "." + host
}

// HostOf is an account's host from the Copilot CLI's
// ("https://acme.ghe.com"); ok is false for one magpie can't serve.
func HostOf(cli string) (string, bool) {
	if cli == "" {
		return "", true
	}
	h, err := CopilotHost(cli)
	return h, err == nil
}

func DeviceURL(host string) string {
	if host == "" {
		return GitHubDeviceURL
	}
	return GHEOrigin(host, "") + "/login/device/code"
}

func OAuthURL(host string) string {
	if host == "" {
		return GitHubTokenURL
	}
	return GHEOrigin(host, "") + "/login/oauth/access_token"
}

func DevicePage(host string) string {
	if host == "" {
		return "https://github.com/login/device"
	}
	return GHEOrigin(host, "") + "/login/device"
}

func UserURLFor(host string) string {
	if host == "" {
		return CopilotUserURL
	}
	return GHEOrigin(host, "api") + "/copilot_internal/user"
}

func GitHubUserURLFor(host string) string {
	if host == "" {
		return GitHubUserURL
	}
	return GHEOrigin(host, "api") + "/user"
}
