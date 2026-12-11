package opencode

import "github.com/yetone/magpie/internal/platform/lazyre"

// OpenCodeListEvery is how often, as RefreshEvery writes it, the gateway
// fetches an OpenCode Go or Zen provider's list when its user set no
// RefreshEvery: OpenCode changes the models its gateways serve over days,
// and a list fetched once, when the provider was added, kept models they
// had taken off (plugins#1818). One small request, four times a day.
// "off" (magpie provider refresh-every <id> off) asks it only when told.
const OpenCodeListEvery = "6h"

// Replacement is the model OpenCode's 410 for a deprecated model
// names in its place: "Model hungerg-free has been deprecated. Use step-5
// instead."
var Replacement = lazyre.New(`(?i)\bmodel (\S+) has been deprecated\.?\s*use (\S+?) instead`)
