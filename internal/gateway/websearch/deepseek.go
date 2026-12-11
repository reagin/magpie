package websearch

import (
	"encoding/json"
	"net/http"

	"github.com/yetone/magpie/internal/gateway/fastjson"
)

var (
	DeepSeekSearchTool  = json.RawMessage(`{"type":"deepseek_web_search","name":"deepseek_web_search"}`)
	DeepSeekReadURLTool = json.RawMessage(`{"type":"deepseek_read_url","name":"deepseek_read_url"}`)
)

// DeepSeekRefused is the unfit key remembering a provider+model whose
// upstream rejected deepseek_web_search / deepseek_read_url with 400 so later
// turns stay on web_search_20250305.
func DeepSeekRefused(model string) string { return "deepseek_web_tools\x00" + model }

// DeepSeekRefusal reports whether a 400 error body from DeepSeek
// refused the swapped native web tools by naming deepseek_web_search or
// deepseek_read_url. Generic "tools:" errors without those names (such as a
// broken client tool schema) do not match, avoiding unnecessary retries or
// false markUnfit.
func DeepSeekRefusal(status int, errBody []byte) bool {
	return status == http.StatusBadRequest &&
		(fastjson.BodyHas(errBody, "deepseek_web_search") || fastjson.BodyHas(errBody, "deepseek_read_url"))
}
