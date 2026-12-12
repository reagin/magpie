package pi

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/tidwall/jsonc"
	"github.com/yetone/magpie/internal/platform/filememo"
	"github.com/yetone/magpie/internal/usage/sessions/store"
	"github.com/yetone/magpie/internal/usage/sessions/zcode"
)

// Gateway is whether a provider is magpie's own entry, in agent's files.
func Gateway(agent, provider string) bool {
	if provider == "magpie" || provider == "dial" {
		return true
	}
	return agent == "cindy" && CindyGatewayProvider(provider)
}

// ModelsGateway reads the models.json in dir through filememo, which
// reads a file written just now again (#8273). None when dir is "" or the
// file is not there or can't be read.
func ModelsGateway(dir string) *store.PiGateways {
	out := &store.PiGateways{Providers: map[string]bool{}, Models: map[string]bool{}}
	if dir == "" {
		return out
	}
	bases, err := filememo.Read("sessions pi models", filepath.Join(dir, "models.json"), func(b []byte) (map[string]string, error) {
		var m struct {
			Providers map[string]struct {
				BaseURL string `json:"baseUrl"`
				Models  []struct {
					ID      string `json:"id"`
					BaseURL string `json:"baseUrl"`
				} `json:"models"`
			} `json:"providers"`
		}
		if err := json.Unmarshal(jsonc.ToJSON(b), &m); err != nil {
			return nil, err
		}
		// a provider's base URL under its id, a model's own under
		// provider NUL model
		bases := map[string]string{}
		for id, p := range m.Providers {
			bases[id] = p.BaseURL
			for _, e := range p.Models {
				if e.BaseURL != "" {
					bases[id+"\x00"+e.ID] = e.BaseURL
				}
			}
		}
		return bases, nil
	})
	if err != nil {
		return out
	}
	for k, base := range bases {
		if strings.Contains(k, "\x00") {
			out.Models[k] = zcode.GatewayBase(base)
		} else {
			out.Providers[k] = zcode.GatewayBase(base)
		}
	}
	return out
}

// CindyGatewayProvider is whether a provider id is the one Cindy gives
// magpie's import link: "magpie-" and eight lowercase hex digits. A
// provider the user adds in Cindy by hand under the name Magpie is
// "magpie", or "magpie-2" beside another (its slug), never this shape.
func CindyGatewayProvider(id string) bool {
	rest, ok := strings.CutPrefix(id, "magpie-")
	if !ok || len(rest) != 8 {
		return false
	}
	for _, r := range rest {
		if !('0' <= r && r <= '9' || 'a' <= r && r <= 'f') {
			return false
		}
	}
	return true
}

type CallLine struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	Timestamp string `json:"timestamp"`
	Cwd       string `json:"cwd"` // session
	Parent    string `json:"parentSession"`
	Provider  string `json:"provider"` // model_change, usage, model_usage
	ModelID   string `json:"modelId"`  // model_change
	Model     string `json:"model"`    // usage, model_usage; omp's model_change, as provider/model
	Usage     *Usage `json:"usage"`
	Message   *struct {
		Role       string      `json:"role"`
		Provider   string      `json:"provider"`
		Model      string      `json:"model"`
		Usage      *Usage      `json:"usage"`
		DurationMs float64     `json:"durationMs"` // Pi's
		Duration   float64     `json:"duration"`   // omp's, in milliseconds
		TTFT       float64     `json:"ttft"`       // omp's
		Details    *subResults `json:"details"`    // toolResult
	} `json:"message"`
}

// CallsBegin starts a session file read from its start.
func CallsBegin(st *store.CallFile, f store.File) {
	st.Session = strings.TrimPrefix(f.Key, f.Agent+":")
	st.Pi = &store.PiCarry{StepTimes: f.Agent == "stepcode"}
}

// CallsKept is whether st holds what reading on needs: a disk shard
// written before the carry was kept there does not, and its file is read
// whole again once it changes.
func CallsKept(st *store.CallFile) bool { return st.Pi != nil }
