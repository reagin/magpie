package imagegen

import (
	"context"
	"net/http"
	"time"
)

// How long a drawing may take, and whether a refusal is worth waiting out.

// GivenTo says how long the drawing in ctx was given, or, for a request
// that isn't one, how long it ran since start.
func GivenTo(ctx context.Context, start time.Time) time.Duration {
	if d, ok := DrawWaitOf(ctx); ok {
		return d
	}
	return time.Since(start).Round(time.Second)
}

// videoBusy is whether a status check's answer means "ask later": 429, or
// 503 and any other answer with a Retry-After.
func Busy(code int, wait time.Duration) bool {
	return code == http.StatusTooManyRequests || code == http.StatusServiceUnavailable || (code >= 400 && wait > 0)
}

// drawWaitKey marks a request's context as a drawing's (or a video's),
// given the time it holds: the vendor is waited on for that long, past the
// 10 minutes upstreamTransport gives any other request to begin answering
// (an images API answers only once it has drawn), and what ran out of time
// says how long it was given.
type drawWaitKey struct{}

// DrawWithin is ctx with d to draw in: its deadline, and the mark.
func DrawWithin(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithValue(ctx, drawWaitKey{}, d), d)
}

// DrawWaitOf is the time ctx was given to draw in, if it was.
func DrawWaitOf(ctx context.Context) (time.Duration, bool) {
	d, ok := ctx.Value(drawWaitKey{}).(time.Duration)
	return d, ok
}
