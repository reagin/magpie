package provider

import (
	"cmp"
	"time"

	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/settings"
)

// MediaCost prices measured media at the serving provider, key and time.
// The model's local ID selects user prices and rate windows. The sent ID
// selects the catalog tariff.
func (p Provider) MediaCost(s settings.Settings, model, sent string, endpoint Protocol, at time.Time, use catalog.MediaUse) (float64, bool) {
	if price, set := userPrice(s, p, model); set {
		return 0, price.Same(catalog.Price{})
	}
	if p.FreeModel(model) {
		return 0, true
	}
	cost, ok := catalog.MediaCost(p.priceCatalogsOf(), cmp.Or(sent, model), use)
	if !ok {
		return 0, false
	}
	if p.Account == nil {
		key := ""
		if p.Key != "" {
			key = keyID(p.Key)
		}
		p = p.atCallRate(key, endpoint)
	}
	if p.PriceRate > 0 || p.zeroRate {
		cost *= p.PriceRate
	}
	if rate := RateAt(p.pricedWindows(s, model), at); rate > 0 {
		cost *= rate
	}
	return cost, true
}
