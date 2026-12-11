package opencode

import "github.com/yetone/magpie/internal/platform/lazyre"

// openCodeNotIncluded is Go's word for a model its plan doesn't include,
// the apostrophe typed either way.
var openCodeNotIncluded = lazyre.New(`(?i)\bmodel \S+ (isn't|isn’t|is not) included in OpenCode\b`)

// OpenCodeNotIncluded says s holds OpenCode Go's refusal of a model its
// plan doesn't include.
func OpenCodeNotIncluded(s string) bool { return openCodeNotIncluded.MatchString(s) }
