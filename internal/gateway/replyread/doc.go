// Package replyread tells what an upstream's reply carries, in any of the
// protocols the gateway speaks: whether an event's part says anything,
// thinks or is blank (Part), whether a reply ended empty or incomplete,
// and the refusals a vendor names by a finish reason or an error code
// (FilterReasons, PolicyRefusal, Refused). It also holds the words magpie
// writes into an error itself (MagpieSays, Empty, Relooped), so a reader
// tells them from an upstream's. What one event is as a whole, which needs
// magpie's loop notices, is the gateway's (streamEvent).
package replyread
