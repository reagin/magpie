// Package antigravity is what the gateway knows of Antigravity accounts
// apart from sending their requests: the id a request goes out under
// (SentID), the system-prompt lines Antigravity turns a request away for
// and the rewording that gets them past it (TurnsAway, Cloak,
// CloakMessages), the hints a turned-away agent is told (Hint), and how
// that refusal reads in a reply (TurnedAway). The account's catalogue,
// sign-in and quota are provider/antigravity's.
package antigravity
