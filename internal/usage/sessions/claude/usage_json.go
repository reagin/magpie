package claude

import (
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// UsageFields is a Claude Code message's usage object, as json.Unmarshal
// reads it.
type UsageFields struct {
	Input      int                    `json:"input_tokens"`
	Output     int                    `json:"output_tokens"`
	CacheRead  int                    `json:"cache_read_input_tokens"`
	CacheWrite int                    `json:"cache_creation_input_tokens"`
	Creation   *store.CCCacheCreation `json:"cache_creation"`
}
