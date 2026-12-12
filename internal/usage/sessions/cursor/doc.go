// Package cursor reads Cursor's sessions: the CLI's chat stores and their
// copies (cursor.go), the editor's composers in its state database
// (editor.go), and the snapshots a read takes of a store in use
// (snapshot.go). What needs the sessions package's listing and caches
// stays there, in the files of the same names (cursor*.go).
package cursor
