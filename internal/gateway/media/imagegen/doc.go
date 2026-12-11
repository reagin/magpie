// Package imagegen draws images at the vendors' own APIs (Vendors): the
// request each takes and how its answer reads, the size tiers each draws
// at, and how long a drawing may take. A vendor that needs more than one
// request has a file of its own; vendors.go has the table and the rest.
// An OpenAI-shaped images API and the subscriptions that draw stay with
// the gateway.
package imagegen
