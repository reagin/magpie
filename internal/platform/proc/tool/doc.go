// Package tool finds the programs magpie runs as the user's own shell
// would: on the login shell's PATH and the folders installers use (Find,
// In, find.go, path_other.go), through node version managers and mise's
// wrappers (nodever.go, wrapper.go), answered from a listing kept fresh
// and settled between changes (Look, listing.go, look.go, reach.go); and
// a program's version (version.go). The login shell's environment it
// reads (LoginEnv, ProxyVars) is shared with what starts the programs.
package tool
