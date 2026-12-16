package gateway

import (
	"encoding/json"
	"net/url"
	"time"
	"unicode/utf8"

	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/gateway/media/imagegen"
	"github.com/yetone/magpie/internal/gateway/media/videogen"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/settings"
)

func retrievalEndpoint(path string, native *media.Ask) string {
	if native != nil && native.Exchange == nil {
		if upstream, err := url.Parse(native.URL); err == nil && upstream.Path != "" && upstream.Path != path {
			return path + " → " + upstream.Path
		}
	}
	return path
}

func mediaCost(p provider.Provider, model, sent string, endpoint provider.Protocol, at time.Time, use catalog.MediaUse) *float64 {
	cost, ok := p.MediaCost(settings.Load(), model, sent, endpoint, at, use)
	if !ok {
		return nil
	}
	return &cost
}

func drawMediaUse(d imagegen.Drawing, result imagegen.Drawn) catalog.MediaUse {
	u := catalog.MediaUse{Resolution: result.Resolution, Parts: result.MediaTokens}
	if len(d.Images) == 0 {
		if _, counted := u.Parts["text.input"]; !counted && result.Input > 0 {
			u.Set("text.input", float64(result.Input))
		}
		if _, counted := u.Parts["image.input"]; !counted {
			u.Set("image.input", 0)
		}
	}
	u.Set("image.input:image", float64(len(d.Images)))
	u.Set("image.output:image", float64(len(result.Images)))
	return u
}

func videoMediaUse(model string, f videogen.Filming) catalog.MediaUse {
	resolution := videogen.Resolution(model, f.Size)
	if resolution == "" {
		resolution = f.Size
	}
	u := catalog.MediaUse{Resolution: resolution}
	if seconds, err := videogen.ParseSeconds(f.Seconds); err == nil {
		u.Set("video.output:second", float64(seconds))
	}
	if !f.HasContent() && f.Extra["video"] == nil && f.Extra["video_url"] == nil && f.Extra["videos"] == nil && f.Extra["input_video"] == nil && f.Extra["reference_videos"] == nil {
		u.Set("video.input:second", 0)
	}
	if !f.HasContent() {
		count := len(f.References)
		if f.Start != nil {
			count++
		}
		if f.End != nil {
			count++
		}
		u.Set("image.input:image", float64(count))
	}
	return u
}

// A retrieval reports billing measurements separately from the token
// counters exposed by its response and the ordinary token ledger.
type mediaRetrieval interface {
	mediaUse(answer []byte, in, out int) catalog.MediaUse
}

func (sp *speechRequest) mediaUse(_ []byte, in, out int) catalog.MediaUse {
	var u catalog.MediaUse
	var text *string
	if json.Unmarshal(sp.req["input"], &text) == nil && text != nil {
		u.Set("text.input:character", float64(utf8.RuneCountInString(*text)))
	}
	if in+out > 0 {
		u.Set("text.input", float64(in))
		u.Set("audio.output", float64(out))
	}
	return u
}

func (a *audioForm) mediaUse(answer []byte, _, _ int) catalog.MediaUse {
	var u catalog.MediaUse
	var res struct {
		Duration *float64 `json:"duration"`
		Usage    struct {
			Seconds *float64 `json:"seconds"`
			Output  *int     `json:"output_tokens"`
			Input   *struct {
				Text  *int `json:"text_tokens"`
				Audio *int `json:"audio_tokens"`
			} `json:"input_token_details"`
		} `json:"usage"`
	}
	if json.Unmarshal(answer, &res) != nil {
		return u
	}
	if seconds := res.Usage.Seconds; seconds != nil && *seconds >= 0 {
		u.Set("audio.input:second", *seconds)
	} else if res.Duration != nil && *res.Duration >= 0 {
		u.Set("audio.input:second", *res.Duration)
	}
	if d := res.Usage.Input; d != nil {
		if d.Text != nil {
			u.Set("text.input", float64(*d.Text))
		}
		if d.Audio != nil {
			u.Set("audio.input", float64(*d.Audio))
		}
	}
	if res.Usage.Output != nil {
		u.Set("text.output", float64(*res.Usage.Output))
	}
	return u
}
