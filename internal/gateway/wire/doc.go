// Package wire is the four request protocols magpie speaks and turns
// into one another: Anthropic's Messages (anthropic*.go), OpenAI's Chat
// Completions (chat*.go) and Responses (responses*.go), and Gemini's
// generateContent (gemini*.go). It holds each protocol's request, reply
// and stream shapes, the pieces the gateway builds and reads them with,
// the rewrites a vendor's quirks call for (Shape*, With*, Without*), the
// ids and thinking signatures a conversation carries across protocols
// (gemini_signature.go, gemini_sigstore.go), what Google's Code Assist
// envelope needs of a Gemini history and how its streamed text is read
// (codeassist*.go), the Responses WebSocket's
// messages (responses_ws.go), the effort, level and model a try went
// out at (effort.go), and the headers a call keeps for its log
// (headers.go). What sends a request or needs a Server stays with the
// gateway, in its files of the same names.
package wire
