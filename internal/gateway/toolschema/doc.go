// Package toolschema rewrites the JSON Schemas of a request's tools for
// the vendors that read them their own way, and puts a reply's tool
// arguments back as the client declared them: DeepSeek's and Grok's
// patterns, Kimi's enums and $refs, Gemini's type lists and free-form
// objects, Copilot's Gemini models, Antigravity's OpenAPI subset, oneOf
// read as anyOf, $ref loops unrolled, Grok's whole numbers. One file to
// each vendor; which rules apply to a request is the gateway's to decide.
package toolschema
