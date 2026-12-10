// Package notices holds the third-party notices every magpie binary
// carries (THIRD_PARTY_NOTICES beside this file): `magpie licenses` prints
// them.
package notices

import _ "embed"

// Text is THIRD_PARTY_NOTICES.
//
//go:embed THIRD_PARTY_NOTICES
var Text string
