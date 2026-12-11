package antigravity

import (
	"slices"
	"sync"

	"github.com/yetone/magpie/internal/provider/catalog"
)

// Noted serialises noteAntigravityList's read, merge and save of
// the pooled list, for two accounts' readings at once not to save over
// each other's.
var Noted sync.Mutex

// SameModelIDs says two lists name the same models in the same order.
func SameModelIDs(a, b []catalog.Model) bool {
	return slices.EqualFunc(a, b, func(x, y catalog.Model) bool { return x.ID == y.ID })
}
