// Package media is what the vendors' own media APIs share: which vendor a
// provider's key is for and the root of its API (Vendor, DashScope,
// IsArk…), how a vendor's errors read, the pictures a request carries, and
// the Transport the gateway gives the adapters to reach the vendors. Each
// kind of media is a package under it, one file to each vendor: videogen
// makes videos, imagegen draws images. They import media; media imports
// none of them. Serving /v1/videos and /v1/images, holding keys and
// accounts to their limits, recording usage, and a WorkBuddy plan's own
// media, read from its account's config, stay with the gateway.
package media
