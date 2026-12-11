// Package websearch is what magpie's own web search knows apart from the
// gateway: how each search API's answer and errors read (ReadAnswer), the
// pages of several mixed into one list (Mix), how long a key that was
// turned away rests (RestKey, KeyRest), what a web_search call narrows its
// search by (Scope), and the citations a reply's lines get (Citer).
// Asking the APIs, signing in, logging and the tool loops stay with the
// gateway.
package websearch
