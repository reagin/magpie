// Package failwords reads what an upstream's failure says in words: the
// kind of limit it names (out of credit, a plan used up, a rate or a
// cap on requests in flight, a vendor too busy), each vendor's own
// phrasing for an account it restricted or turned off, Go's words for a
// connection that never answered, and when the refusal says the account
// or model is back (ResetsAt, ResetsAfter, ResetsWritten). How long a
// candidate then sits out, and what is tried next, is the gateway's.
package failwords
