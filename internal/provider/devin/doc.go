// Package devin is the Devin CLI's side apart from the provider list that
// holds the account: finding the CLI and where it keeps its sign-in, and
// reading its own report of who is signed in (devin.go, accounts.go), the
// model families it lists, flattened to a catalog with their efforts,
// windows and reply caps, less the routers its chat API can't serve
// (devin.go), and what its API says of each variant's images
// (images.go). Each file is named as the provider's devin*.go that keeps
// the rest.
package devin
