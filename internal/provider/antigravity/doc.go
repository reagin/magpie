// Package antigravity is a Google account's side of Antigravity and its
// agy CLI apart from the provider list that holds the account: agy's
// keyring and token files (keyring.go), the ACP sessions magpie keeps
// with agy and their quota (acp.go), picking and switching agy's own
// sign-in and the record of those switches (pick.go, switch.go,
// switches.go), reading its usage on a schedule (auto.go, auto_read.go,
// asked.go), moving the withdrawn plugin's accounts onto the agy CLI
// (move.go), and the models and pool of the Antigravity app (models.go,
// pool.go, original.go). Each file is named as the provider's agy_*.go or
// antigravity_*.go that keeps the rest.
package antigravity
