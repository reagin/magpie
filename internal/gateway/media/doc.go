// Package media is what the gateway knows of the vendors that make videos
// and images: which API a provider makes them at (VideoAPIOf), the request
// each vendor's API takes and how its answers read, which models a
// provider offers, and the ids magpie gives the videos it starts. It asks
// the vendors through the Transport the gateway gives it. Serving
// /v1/videos, holding keys and accounts to their limits, recording usage
// and a WorkBuddy plan's own videos, read from its account's config, stay
// with the gateway.
package media
