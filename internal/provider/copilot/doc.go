// Package copilot is a GitHub account's side of Copilot apart from the
// provider list that holds the account: signing in with GitHub's device
// flow, on github.com or a GitHub Enterprise host (signin.go, ghe.go),
// the Copilot CLI's own sign-in and headers (cli.go), the accounts kept
// and what each is entitled to (accounts.go, entitlement.go, tos.go),
// tokens that lapse or are refused (lapsed.go, refused.go), the Auto
// model's sessions (auto.go) and the pool of accounts (pool.go). Each
// file is named as the provider's copilot_*.go that keeps the rest.
package copilot
