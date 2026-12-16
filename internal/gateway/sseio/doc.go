// Package sseio reads and writes server-sent events as the APIs the
// gateway speaks stream them: Read splits a stream into its events, Writer
// sends them to a client with keepalive comments, and BareErrors turns an
// upstream's bare JSON error, sent where an event was due, into one.
// EventEnd, EventData, WithData and TidyEvents work on a stream's bytes
// in place, for the gateway's rewriters of a reply's events. It knows no
// API's events.
package sseio
