package settings

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/platform/filememo"
)

// clientAgents is ClientAgents as kept: the clients' names lower-cased and
// trimmed, an empty name or agent left out.
func clientAgents(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
		if k != "" && v != "" {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// usageBound is UsageBound as kept: each id trimmed, a pair with an empty
// side or bound to itself left out.
func usageBound(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if k != "" && v != "" && k != v {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// UsageClear is one clear of the Usage page's figures: the calls up to At
// (Unix milliseconds) of Model at Provider, as the page's Models list
// names them (the model counted under its usage alias, the provider under
// the id it is shown by now), stop being counted there. Both "" is every
// call.
type UsageClear struct {
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	At       int64  `json:"at"`
}

// Time is when the clear was made.
func (c UsageClear) Time() time.Time { return time.UnixMilli(c.At) }

// Covers is whether c clears every call o clears: everything, or the same
// model, up to a time no earlier.
func (c UsageClear) Covers(o UsageClear) bool {
	return c.At >= o.At && (c.Provider == "" && c.Model == "" || c.Provider == o.Provider && c.Model == o.Model)
}

// usageCleared is UsageCleared as kept: one without a time left out, and
// one another covers (a later clear of everything, or of the same model)
// dropped, so the list holds no more than one a model.
func usageCleared(in []UsageClear) []UsageClear {
	var out []UsageClear
	for i, c := range in {
		c.Provider, c.Model = strings.TrimSpace(c.Provider), strings.TrimSpace(c.Model)
		if c.At <= 0 {
			continue
		}
		covered := false
		for j, o := range in {
			o.Provider, o.Model = strings.TrimSpace(o.Provider), strings.TrimSpace(o.Model)
			// of two the same, the first is kept
			if j != i && o.At > 0 && o.Covers(c) && (!c.Covers(o) || j < i) {
				covered = true
				break
			}
		}
		if !covered {
			out = append(out, c)
		}
	}
	return out
}

// ClearUsage adds a clear of the Usage page's figures up to at: of model at
// provider, or of everything with both "". It changes UsageCleared alone,
// from what the file holds now, so a save elsewhere from an older snapshot
// isn't undone; a settings file that can't be read is left as it is, with
// the error.
func ClearUsage(provider, model string, at time.Time) error {
	provider, model = strings.TrimSpace(provider), strings.TrimSpace(model)
	if model == "" && provider != "" {
		return fmt.Errorf("a clear of %q's usage names its model", provider)
	}
	if at.UnixMilli() <= 0 {
		return fmt.Errorf("a clear of usage needs a time")
	}
	defer lockFile()()
	s, err := loadChecked()
	if err != nil {
		return err
	}
	s.UsageCleared = usageCleared(append(slices.Clone(s.UsageCleared), UsageClear{Provider: provider, Model: model, At: at.UnixMilli()}))
	return save(s, false)
}

// UsageClearedNow is Load().UsageCleared, parsed again only once the file
// changed: every read of the usage pages asks for it.
func UsageClearedNow() []UsageClear {
	fileMu.RLock()
	defer fileMu.RUnlock()
	m, err := filememo.Read("settings.usageCleared", Path(), func(b []byte) ([]UsageClear, error) {
		if len(bytes.TrimSpace(b)) == 0 {
			return nil, nil
		}
		var s struct {
			UsageCleared []UsageClear `json:"usageCleared"`
		}
		if err := json.Unmarshal(b, &s); err != nil {
			return nil, err
		}
		return usageCleared(s.UsageCleared), nil
	})
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		// what load makes of a file that doesn't parse (its last good
		// generation), not none
		return usageCleared(load().UsageCleared)
	}
	return m
}

// ClientAgentsNow is Load().ClientAgents, parsed again only once the file
// changed: the usage pages ask for it on every read of the ledger, which
// the gateway does too, and the whole settings file is more to parse.
func ClientAgentsNow() map[string]string {
	fileMu.RLock()
	defer fileMu.RUnlock()
	m, err := filememo.Read("settings.clientAgents", Path(), func(b []byte) (map[string]string, error) {
		if len(bytes.TrimSpace(b)) == 0 {
			return nil, nil
		}
		var s struct {
			ClientAgents map[string]string `json:"clientAgents"`
		}
		if err := json.Unmarshal(b, &s); err != nil {
			return nil, err
		}
		return clientAgents(s.ClientAgents), nil
	})
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		// what load makes of a file that doesn't parse (its last good
		// generation), not none
		return clientAgents(load().ClientAgents)
	}
	return m
}

// ForgetUsageClears drops every clear of the usage pages' figures, once
// the calls they hid are gone (the Usage page's Clear all removes them):
// a mark left would hide nothing but the calls still going as it was made.
func ForgetUsageClears() error {
	defer lockFile()()
	s, err := loadChecked()
	if err != nil {
		return err
	}
	if len(s.UsageCleared) == 0 {
		return nil
	}
	s.UsageCleared = nil
	return save(s, false)
}
