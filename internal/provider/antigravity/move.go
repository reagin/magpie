package antigravity

import "strings"

// Antigravity's accounts, onto Antigravity (local agy CLI). The withdrawn
// Antigravity plugin (and the built-in before it) signed in with
// Antigravity's own Google OAuth client, the one agy's own sign-in uses
// (1071006060591-…), so agy takes those sign-ins as its own: agy-cli's
// auth.import gives each an agy home of its own and keeps it once agy runs
// with it there. The token goes nowhere it didn't go: agy sends it to
// Google, as Antigravity did (@tongzhenbao on X). AgyCLIID and
// AgyCLIPackage are that plugin: `magpie accounts add antigravity` adds
// it when it isn't here (#7828).
const (
	AgyCLIID      = "agy-cli"
	AgyCLIPackage = "@magpie-community/opencode-agy-cli-auth"
	// 0.1.224: a list that isn't the account's says why, beside the
	// fellBack mark (Symbol.for("magpie.fellBackWhy")): agy not found and
	// where it looked, agy not signed in, `agy models` failing with agy's
	// own last line, or agy still listing, instead of the host's "couldn't
	// get its vendor's list" (DistantGuy on Discord); 0.1.223: a banned
	// account's notice with its appeal link fails the turn (plugins#2084);
	// 0.1.222: a launcher that can't run in an account home is not a
	// refused sign-in (plugins#1718);
	// 0.1.221: a client's read of agy's saved tool output
	// (brain/<session>/.system_generated/steps/<n>/output.txt) is answered
	// only from the sessions of the conversation asking, never another
	// conversation's (plugins#2027), and the sessions the bridge opened
	// are removed from agy's folder once past use (0.1.220, plugins#2024);
	// 0.1.219: a reply that agy ends with its status notice ("⚠
	// RESOURCE_EXHAUSTED (code 429): …") fails as the error that code
	// names, with the 429's reset as Retry-After, instead of reaching the
	// client as a 200 (0.1.216, plugins#1416), and a response agy-cli
	// estimated is marked magpie_estimated / magpie_deferred so a turn
	// books what agy counted, and a reused agy reads its step store
	// again (plugins#1917);
	// 0.1.218: what Google said of one account (disabled for its Terms
	// of Service, a #3501 refusal) is no longer said of another once agy
	// holds that one, and a request of the account agy holds now never
	// goes on in an agy started on the one before; a working account was
	// refused as disabled for ten minutes, and rested a month on that
	// refusal (nowayjose2022 on X);
	// 0.1.215: agy's quota is read on a folder of its own, with the
	// sign-in and settings and none of the conversations agy's backend
	// went through on each read's start (1.2s user and 3.9s system CPU
	// with 1,819 conversations, 0.3s and 0.1s without; tmr11235 on X,
	// 4,162 of them on a four-core server, read every ten minutes);
	// 0.1.214: agy's summaries cache (jetbox_summaries_proto.pb) is a
	// file again, not the folder 0.1.207 put there, so a new agy reads
	// the cache instead of every conversation's store (4,162
	// conversations, 6.35 GB, ~400s at ~1550% CPU per agy; tmr11235 on
	// X); the conversations agy would resume are taken out of it instead.
	// `agy usage` read every conversation too, and ran once per account
	// at the same time; now it reads the cache, one at a time;
	// 0.1.210: a new conversation opens its session in the agy of one
	// quiet for a minute instead of starting another, and at most two
	// quiet agy are kept (four requests at a time left seven agy of
	// ~750MB; tmr11235 on X);
	// 0.1.206: tool results that arrive after the model's final reply open
	// the next prompt instead of a second reply glued onto the first in
	// the same message (plugins#1961);
	// 0.1.203: a client's web search is answered with agy's own
	// search_web, as web_search blocks, when this magpie says it never
	// picks agy-cli to search for another model by itself
	// (magpie.askedOnlySearches; tmr11235 on X);
	// 0.1.186: a usage read asked as printOnly runs `agy -p /usage`
	// alone, never agy acp or agy's TUI, the one magpie makes when the
	// user refreshes agy's usage (agy_asked.go, plugins#1824);
	// 0.1.161: every agy session runs agy's default agent, not a custom
	// one, which agy 1.5.17 bills at about 4x the quota (plugins#1680,
	// google-antigravity/antigravity-cli#1890), and needs agy 1.5.19;
	// 0.1.145: a Claude Code conversation keeps its agy session when a
	// Bash cd moves its working folder or ToolSearch loads a tool mid-turn,
	// instead of replaying it into a new one (_paper_hands on X), and
	// AGY_BRIDGE_STRICT_REPLAY refuses a replay that would leave history
	// out (NullBurn, plugins#1495); 0.1.143: a Claude Code model switch,
	// which rewrites the system prompt's model line, keeps the agy session
	// instead of replaying the
	// conversation into a new one (chet030714 on X); 0.1.142: a tool loop
	// cut by a plugin host restart resumes its agy session with only the
	// step's results (chet030714, xuanbo1889245 on X);
	// 0.1.140: usage is read through agy alone (`agy -p /usage`), never
	// with agy's stored token against Google's quota endpoints, and a
	// slow read says agy is still reading instead of "timed out"
	// (9uK7K2AqpF10987, Jayc1world on X); 0.1.139: a replay over agy's
	// 128 KiB prompt cap goes in whole over
	// several prompts instead of being cut to the newest turns
	// (yayoi_no_yume on X); 0.1.133: each account moved gets an agy home
	// of its own, and a request of one never goes on in another's agy, so
	// one account's 429 no longer rests the other (Archivemylife on X);
	// 0.1.68: auth.import takes the old plugin's sign-ins
	CLIMin = "0.1.224"
)

// KeyBefore puts a provider's bare key (its first account) before its
// "#…" ones, the rest in order.
func KeyBefore(a, b string) bool {
	ah, bh := strings.Contains(a, "#"), strings.Contains(b, "#")
	if ah != bh {
		return !ah
	}
	return a < b
}
