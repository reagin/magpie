package opencode

import "github.com/yetone/magpie/internal/platform/lazyre"

// notIncluded is Go's word for a model its plan doesn't include,
// the apostrophe typed either way.
var notIncluded = lazyre.New(`(?i)\bmodel \S+ (isn't|isn’t|is not) included in OpenCode\b`)

// NotIncluded says s holds OpenCode Go's refusal of a model its
// plan doesn't include.
func NotIncluded(s string) bool { return notIncluded.MatchString(s) }
