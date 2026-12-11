// Package media is what the gateway knows of the vendors that make videos
// and images: which API a provider makes them at (VideoAPIOf,
// ImageVendors), the request each vendor's API takes and how its answers
// read, the sizes and tiers each takes, which models a provider offers,
// and the ids magpie gives the videos it starts. It asks the vendors
// through the Transport the gateway gives it. Serving /v1/videos and
// /v1/images, an OpenAI-shaped images API's own requests, holding keys
// and accounts to their limits, recording usage, and a WorkBuddy plan's
// own media, read from its account's config, stay with the gateway.
package media
