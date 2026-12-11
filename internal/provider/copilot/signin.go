package copilot

import "time"

// PollMisses is how many polls of GitHub's token endpoint in a row
// may fail (no answer, an error status, a body that isn't JSON) before the
// sign-in fails with the last one's error, rather than wait out
// signInTimeout saying nothing (#723).
var PollMisses = 5

// FinishWait bounds what follows GitHub's token: asking whose
// account it is and its Copilot plan. An answer that never comes (a proxy
// that holds api.github.com) failed nothing until signInTimeout (#723).
var FinishWait = time.Minute

// ClientID is the OAuth app of Copilot's editors.
const ClientID = "Iv1.b507a08c87ecfe98"

// GitHub's device flow; vars so tests can point them elsewhere.
var (
	GitHubDeviceURL = "https://github.com/login/device/code"
	GitHubTokenURL  = "https://github.com/login/oauth/access_token"
)
