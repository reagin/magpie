package antigravity

import "github.com/yetone/magpie/internal/provider/catalog"

// Original is what Antigravity counts Gemini 4 Carbon and Gemini
// 4 Argon at: their original price, not the introductory one the Gemini API
// charges until 2026-11-30. Google's own page
// (https://ai.google.dev/gemini-api/docs/pricing, read 2026-11-19) lists both
// at "$2.00 through November 30, 2026. $4.00 starting December 1, 2026" in,
// $10 then $20 out and $0.10 then $0.20 cached, and models.dev lists the
// introductory $2 / $10 / $0.10. ZhouYimingsjtu on X ran an Ultra 20x plan
// through about $200 of calls and measured Carbon : Neon : Hydrogen at
// 1.64 : 1 : 0.39 ("Carbon在antigravity的订阅其实还是按照原价，并没有用打折价"),
// which the introductory price (0.67 : 1 : 0.5 of a call's cost) can't
// give. Gemini 4 Neon ($3 / $15) and Hydrogen ($1.50 / $7.50) have no
// introductory price. Only Antigravity's route: the Gemini API key, Vertex
// and OpenRouter charge what their own pages list.
var Original = map[string]catalog.Price{
	"gemini-4-carbon": {Input: 4, Output: 20, CacheRead: 0.2},
	"gemini-4-argon":  {Input: 4, Output: 20, CacheRead: 0.2},
}
