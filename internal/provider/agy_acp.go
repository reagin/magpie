package provider

// agy's ACP server (`agy acp`), which an editor drives in place of agy's
// terminal: Orca keeps one running per chat between messages (`agy.exe
// acp --dangerously-skip-permissions`) and stops it itself only after 30
// idle minutes (nativeChatIdleStopMinutes), so a switch waiting for agy
// to quit waited for good (Yanzhongixuy on X, #8429). Like agy itself,
// a running ACP server keeps the account it read at its first session
// and renews that account's token into agy's sign-in, writing it back
// over a switch: agy 1.5.21 did so against a stand-in for Google, and a
// new one started on the switched sign-in loaded the old conversation
// (session/load) on the new account. So one that is idle is ended for a
// switch, and the editor starts it again for the next message:
//
//   - idle is no conversation written to for antigravity.QuietBeforeQuit, as for
//     the Antigravity app: a turn keeps a conversation's -wal written to,
//     and an idle ACP server keeps none;
//   - only an ACP server on the user's own folder, whose conversations
//     are the ones looked at: one with --gemini-dir or --app-data-dir
//     (T3 Code's) is not, and nor is one without its log in
//     ~/.gemini/antigravity-cli/log (acp-server-<time>-<pid>.log, named
//     by its pid), as with GEMINI_HOME set elsewhere;
//   - only when nothing else of agy's runs but the app: an agy in a
//     terminal and the agy-cli plugin's still hold the switch back.
//
// The command line's switch still refuses (SwitchLogin): it says what to
// quit, and ends nothing.

import (
	"strings"
)

// agyQuotaPools is the pool of q a refusal of kind's quota is about: the
// most used of the Gemini pools for "individual", of the others for
// "third-party"; nil when q has none.
func agyQuotaPools(q SubscriptionQuota, kind string) []string {
	best, used := "", -1.0
	for _, w := range q.Windows {
		if w.Pool == "" || w.Model != "" || w.Family != "" || w.Text {
			continue
		}
		if strings.HasPrefix(strings.ToLower(w.Pool), "gemini") != (kind == "individual") {
			continue
		}
		if w.Used > used {
			best, used = w.Pool, w.Used
		}
	}
	if best == "" {
		return nil
	}
	return []string{best}
}
