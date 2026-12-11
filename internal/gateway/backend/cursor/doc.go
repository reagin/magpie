// Package cursor speaks Cursor's agent API for a Cursor account: the Run
// a request becomes (BuildRun, Messages, ToolDef), Connect's framing and
// the protobuf it carries (connect.go), and the stream of events a Run
// answers with, its tool calls handed back to the caller (Stream). Which
// account serves a request, its token and usage, and the bridge to the
// caller's tools stay with the gateway (cursor_serve.go).
package cursor
