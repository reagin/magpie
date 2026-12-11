// Package ir is the gateway's one representation of a call to a model and
// its reply, whichever API they come in or go out in: the request
// (Request), its conversation (Message, Part, Tool), the reply's stream
// (Event, collected by Collector into a Result) and what it cost (Usage),
// with the reasoning-effort scale requests ask on. Each API's reading and
// writing of these, and what the gateway learns of a request on its way,
// stay with the gateway.
package ir
