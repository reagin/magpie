package gateway

import "testing"

func TestCodexNativeEntriesHaveRequiredFields(t *testing.T) {
	for _, cached := range []bool{false, true} {
		entry := map[string]any{"slug": "gpt-6.3-astra", "display_name": "Astra", "visibility": "hide", "priority": 2}
		got := codexMerged([]any{nil, entry}, cached)
		var m map[string]any
		for _, item := range got {
			if native, ok := item.(map[string]any); ok && native["slug"] == entry["slug"] {
				m = native
				break
			}
		}
		if m == nil {
			t.Fatalf("cached %t: missing native entry", cached)
		}
		for _, field := range []string{"base_instructions", "shell_type", "supported_reasoning_levels", "supported_in_api", "truncation_policy", "experimental_supported_tools", "support_verbosity", "supports_reasoning_summaries", "supports_parallel_tool_calls"} {
			if m[field] == nil {
				t.Errorf("cached %t: missing %s", cached, field)
			}
		}
		if m["display_name"] != "Astra" || m["visibility"] != "hide" {
			t.Errorf("cached %t: native fields changed", cached)
		}
	}
}
