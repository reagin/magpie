package gateway

import (
	"net/http"
	"time"
)

// closesWhileDraining has each reply the gateway gives once it drains (a
// SIGTERM, Drain) close its connection, so the client's next request
// dials the container serving after this one rather than going out on a
// connection this one's end closes: the client's next request on it was
// refused (a broken pipe), once for each connection it kept alive.
func (s *Server) closesWhileDraining(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.draining.Load() {
			w.Header().Set("Connection", "close")
		}
		h.ServeHTTP(w, r)
	})
}

// shortDrain is how long the gateway's end waits for its requests when
// it wasn't told to drain: a stop that isn't Docker's (Ctrl-C).
var shortDrain = 2 * time.Second

// drainFor is how long the gateway's end waits for the requests in flight.
func (s *Server) drainFor() time.Duration {
	if g := time.Duration(s.grace.Load()); g > 0 {
		return g // Drain's
	}
	return shortDrain
}

// Drain readies the gateway's end for a stop that should cut nothing: a
// SIGTERM to `magpie serve`, which is how Docker ends it. GET / answers
// 503 from now on, so the health check takes this container out, and once
// ctx ends the requests in flight, a stream a client is reading included,
// are given grace to finish rather than shortDrain's 2s. The listener
// closes as ctx ends: new connections are refused.
func (s *Server) Drain(grace time.Duration) {
	s.grace.Store(int64(grace))
	s.draining.Store(true)
}

// Draining: Drain was called.
func (s *Server) Draining() bool { return s.draining.Load() }

// Grace is the grace Drain gave, shortDrain before it was called.
func (s *Server) Grace() time.Duration {
	if g := time.Duration(s.grace.Load()); g > 0 {
		return g
	}
	return shortDrain
}
