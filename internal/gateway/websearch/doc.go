// Package websearch is what magpie's own web search knows apart from the
// gateway: how each search API's answer and errors read (ReadAnswer), the
// pages of several mixed into one list (Mix), how long a key that was
// turned away rests (RestKey, KeyRest), what a web_search call narrows its
// search by (Scope), and the citations a reply's lines get (Citer).
//
// What each subscription's own search wants and answers is here too, one
// file a vendor: Codex's search model and the pages in its output
// (codex.go), the GLM plan's MCP tool (glm.go), WorkBuddy's search service
// (workbuddy.go), DeepSeek's own web tools (deepseek.go), Ark's
// web_search fields (ark.go) and the agent a Kimi plan searches as
// (own.go). The cards a fetch or search shows in a reply (cards.go) and
// the count of searches an upstream ran itself (tally.go) close it.
// Asking the APIs, signing in, logging and the tool loops stay with the
// gateway.
package websearch
