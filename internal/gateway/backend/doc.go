// Package backend is what the gateway's subscription backends share: the
// tools a subscription's own client is told of (Tool) and the random
// tokens a run needs. Each backend is a package under it that speaks its
// vendor's own protocol: cursor speaks Cursor's agent API, codex the
// Codex backend of a ChatGPT account, claude runs Claude Code for a
// claude.ai account. Which account serves a request, the run's bridge to
// the caller's tools, and usage stay with the gateway.
package backend
