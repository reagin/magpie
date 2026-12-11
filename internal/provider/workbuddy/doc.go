// Package workbuddy is WorkBuddy's side apart from the provider list that
// holds the account: its sites, the China build and WorkBuddy AI, where
// each keeps its sign-in and the session stored there, its tokens and
// business errors, and telling a restricted account's refusal
// (workbuddy.go); the daily check-in's status and claim (checkin.go); and
// switching the WorkBuddy app between sign-ins by its own files, kept
// copies and lock (appswitch.go). Each file is named as the provider's
// workbuddy*.go that keeps the rest; the check-in machinery all vendors
// share stays in the provider's checkin.go.
package workbuddy
