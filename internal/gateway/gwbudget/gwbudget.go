// Package gwbudget is the gateway's budget point: what holds a gateway key
// to the limits its owner set (#585). The gateway asks it before a key's
// request goes to any provider; the server registers internal/usage/budget's
// limiter as it starts.
//
// It fails closed: a request of a key held to a limit is not sent while
// no limiter serves it (ErrUnlimited). A request without a key, or of a
// key with no limit, never asks it.
package gwbudget

import (
	"errors"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/access"
)

// Refusal is why a key's request was turned away, as the client is told.
type Refusal interface {
	error
	// RetryAfter is how long until the limit resets, in whole seconds.
	RetryAfter(now time.Time) int
	// ResetAt is when it resets.
	ResetAt() time.Time
}

// Limiter lets a key's request in, holding what it is expected to use
// until release, or refuses it. body is the request's size in bytes (-1
// unknown) and model the model it named.
type Limiter interface {
	Reserve(who access.Identity, body int64, model string, now time.Time) (release func(), refused Refusal)
}

// Spender is a Limiter that can tell which of a key's limits of some
// models (access.Limit.Models) have nothing left: the gateway leaves
// their models out of the request's candidates (access.Identity.Spent).
type Spender interface {
	Spent(who access.Identity, now time.Time) []access.SpentScope
}

var (
	mu       sync.Mutex
	limiters []*Limiter
)

// Limit serves l until remove. Registering one while another is served
// stacks: the last serves until it is removed.
func Limit(l Limiter) (remove func()) {
	e := &l
	mu.Lock()
	limiters = append(limiters, e)
	mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			mu.Lock()
			defer mu.Unlock()
			for i, x := range limiters {
				if x == e {
					limiters = append(limiters[:i:i], limiters[i+1:]...)
					break
				}
			}
		})
	}
}

// ErrUnlimited is the error a key's request gets when the key is held to
// a limit and nothing can hold it.
var ErrUnlimited = errors.New("this gateway key is held to a limit, but no limiter serves it, so nothing was sent")

// Limiting is the limiter for who's request: nil, nil when who has no
// limit; ErrUnlimited when it has one and none serves. Fail closed.
func Limiting(who access.Identity) (Limiter, error) {
	if !who.Limited() {
		return nil, nil
	}
	mu.Lock()
	defer mu.Unlock()
	if n := len(limiters); n > 0 {
		return *limiters[n-1], nil
	}
	return nil, ErrUnlimited
}
