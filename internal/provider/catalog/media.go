package catalog

import (
	"encoding/json"
	"maps"
	"math"
	"slices"
	"strings"
)

// MediaUse counts the parts of a media call in the units used by the v2
// catalog. Keys name a modality and direction, such as "text.input" for
// tokens and "audio.input:second" for duration. Absent parts are unknown.
type MediaUse struct {
	Parts      map[string]float64
	Resolution string
}

// Set records a measured part, including a measured zero.
func (u *MediaUse) Set(part string, quantity float64) {
	if u.Parts == nil {
		u.Parts = make(map[string]float64)
	}
	u.Parts[part] = quantity
}

type v2Override struct {
	When  map[string]json.RawMessage `json:"when"`
	Price *float64                   `json:"price"`
}

type mediaRate struct {
	part         string
	price        float64
	byResolution map[string]float64
}

func mediaRates(m v2Model) []mediaRate {
	var rates []mediaRate
	for _, modality := range slices.Sorted(maps.Keys(m.Cost)) {
		if modality == "multipliers" {
			continue
		}
		var io v2IO
		if json.Unmarshal(m.Cost[modality], &io) != nil {
			return nil
		}
		for _, dir := range []struct {
			name string
			part *v2Part
		}{{"input", io.Input}, {"output", io.Output}} {
			p := dir.part
			if p == nil {
				continue
			}
			if p.Price == nil || *p.Price < 0 {
				return nil
			}
			unit, scale := p.Unit, 1.0
			switch unit {
			case "", "character":
				scale = 1e-6
			case "minute":
				unit, scale = "second", 1.0/60
			}
			part := modality + "." + dir.name
			if unit != "" {
				part += ":" + unit
			}
			rate := mediaRate{part: part, price: *p.Price * scale}
			for _, override := range p.Overrides {
				if len(override.When) != 1 || override.Price == nil || *override.Price < 0 {
					continue
				}
				var resolution struct {
					Equals string `json:"equals"`
				}
				if json.Unmarshal(override.When["resolution"], &resolution) == nil && resolution.Equals != "" {
					if rate.byResolution == nil {
						rate.byResolution = make(map[string]float64)
					}
					rate.byResolution[strings.ToLower(resolution.Equals)] = *override.Price * scale
				}
			}
			rates = append(rates, rate)
		}
	}
	return rates
}

type mediaIndex struct {
	byProvider map[string]map[string][]mediaRate
	byBare     map[string]map[string][]mediaRate
	maker      map[string]string
	hasModels  bool
}

var mediaPrices mediaIndex // published under loadMu, immutable until replaced

func loadedMedia() mediaIndex {
	loadGen()
	loadMu.Lock()
	defer loadMu.Unlock()
	return mediaPrices
}

func mediaIndexOf(v2 map[string]v2Provider) mediaIndex {
	idx := mediaIndex{
		byProvider: make(map[string]map[string][]mediaRate),
		byBare:     make(map[string]map[string][]mediaRate),
		maker:      make(map[string]string),
	}
	for _, provider := range slices.Sorted(maps.Keys(v2)) {
		models := v2[provider].Models
		for _, id := range slices.Sorted(maps.Keys(models)) {
			m := models[id]
			switch m.Type {
			case "image", "video", "speech", "transcription":
			default:
				continue
			}
			idx.hasModels = true
			bare := strings.ToLower(bareID(id))
			if c := strings.TrimSpace(m.Canonical); strings.Contains(c, "/") && idx.maker[bare] == "" {
				idx.maker[bare] = c
			}
			if rates := mediaRates(m); len(rates) > 0 {
				if idx.byProvider[provider] == nil {
					idx.byProvider[provider] = make(map[string][]mediaRate)
					idx.byBare[provider] = make(map[string][]mediaRate)
				}
				idx.byProvider[provider][id] = rates
				if idx.byBare[provider][bare] == nil {
					idx.byBare[provider][bare] = rates
				}
			}
		}
	}
	return idx
}

func (idx mediaIndex) rates(providers []string, id string) []mediaRate {
	for _, provider := range providers {
		if rates := idx.byProvider[provider][id]; rates != nil {
			return rates
		}
	}
	bare := strings.ToLower(bareID(id))
	for _, provider := range providers {
		if rates := idx.byBare[provider][bare]; rates != nil {
			return rates
		}
	}
	if maker, model, ok := strings.Cut(id, "/"); ok {
		if rates := idx.byProvider[maker][model]; rates != nil {
			return rates
		}
	}
	maker, model, ok := strings.Cut(idx.maker[bare], "/")
	if !ok {
		return nil
	}
	if rates := idx.byProvider[maker][model]; rates != nil {
		return rates
	}
	return idx.byBare[maker][strings.ToLower(bareID(model))]
}

// MediaCost calculates the USD price of the measured parts using the serving
// catalog, or the maker's catalog if the route has no tariff for the model.
// A priced part with no measurement leaves the media cost unknown.
func MediaCost(providers []string, id string, use MediaUse) (float64, bool) {
	rates := loadedMedia().rates(providers, id)
	if len(rates) == 0 {
		return 0, false
	}
	resolution := strings.ToLower(strings.TrimSpace(use.Resolution))
	total := 0.0
	for _, rate := range rates {
		price := rate.price
		if override, ok := rate.byResolution[resolution]; ok {
			price = override
		}
		n, counted := use.Parts[rate.part]
		if !counted && price == 0 && len(rate.byResolution) == 0 {
			continue
		}
		if !counted || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		total += n * price
	}
	return total, !math.IsInf(total, 0)
}
