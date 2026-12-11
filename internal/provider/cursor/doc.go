// Package cursor is Cursor's side apart from the provider list that holds
// the account: finding, installing and keeping current the Cursor CLI
// (cursor.go, install.go), what it says of its version, account, sign-in
// link and token (cursor.go), the models it lists, folded into one model
// per family with its effort levels, and the model picker's (models.go,
// picker.go), and the usage and limits of its plan (usage.go). Each file
// is named as the provider's cursor*.go that keeps the rest; the
// gateway's backend/cursor speaks Cursor's protocol for a request.
package cursor
