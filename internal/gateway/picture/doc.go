// Package picture is the images a request carries, apart from the
// gateway: finding them in each API's body (Walk, Jobs), taking HEIC and
// WebP as JPEG and base64 as the standard alphabet, fitting them to what
// each vendor reads (Codex's budget, Claude's and Mistral's limits,
// Gemini's inline data, the detail asked), and keeping a picture's
// base64 out of a body while the body is held (Lean, Ref). Which provider
// a request goes to, and so which rules apply, is the gateway's.
package picture
