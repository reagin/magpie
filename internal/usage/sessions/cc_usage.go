package sessions

import (
	"encoding/json"
	"strconv"

	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// ccUsageFields is a Claude Code message's usage object, as json.Unmarshal
// reads it.
type ccUsageFields struct {
	Input      int                    `json:"input_tokens"`
	Output     int                    `json:"output_tokens"`
	CacheRead  int                    `json:"cache_read_input_tokens"`
	CacheWrite int                    `json:"cache_creation_input_tokens"`
	Creation   *store.CCCacheCreation `json:"cache_creation"`
}

// ccDecodeUsage is json.Unmarshal(b, u) for a reply's usage object, read
// in place: json.Unmarshal made a decoder of its own for each reply's
// few numbers (160 MB of a first start's read of a real history). What
// it can't be sure of reading as json.Unmarshal does (a key spelt in
// another case, a number that isn't a plain integer, a value of another
// type, a repeated cache_creation) is left to json.Unmarshal.
func ccDecodeUsage(b []byte, u *ccUsageFields) error {
	if v, ok := ccUsageInPlace(b); ok {
		*u = v
		return nil
	}
	return json.Unmarshal(b, u)
}

func ccUsageInPlace(b []byte) (ccUsageFields, bool) {
	u, _, ok := ccUsageParse(b, false)
	return u, ok
}

func ccUsageParse(b []byte, allowCredits bool) (ccUsageFields, ccNum, bool) {
	var u ccUsageFields
	var credits ccNum
	if len(b) == 0 || b[0] != '{' {
		return u, credits, false
	}
	i := store.SkipJSONSpace(b, 1)
	if i < len(b) && b[i] == '}' {
		return u, credits, store.SkipJSONSpace(b, i+1) == len(b)
	}
	creations := 0
	var creation store.CCCacheCreation
	for {
		key, next, ok := store.ScanPlainJSONKey(b, i)
		if !ok {
			return u, credits, false
		}
		i = store.SkipJSONSpace(b, next)
		if i >= len(b) || b[i] != ':' {
			return u, credits, false
		}
		i = store.SkipJSONSpace(b, i+1)
		var dst *int
		switch string(key) {
		case "input_tokens":
			dst = &u.Input
		case "output_tokens":
			dst = &u.Output
		case "cache_read_input_tokens":
			dst = &u.CacheRead
		case "cache_creation_input_tokens":
			dst = &u.CacheWrite
		case "cache_creation":
			if creations++; creations > 1 || i >= len(b) {
				return u, credits, false
			}
			if b[i] == 'n' {
				if i+4 > len(b) || string(b[i:i+4]) != "null" {
					return u, credits, false
				}
				i += 4
			} else if b[i] == '{' {
				i = store.SkipJSONSpace(b, i+1)
				if i < len(b) && b[i] == '}' {
					i++
				} else {
					for {
						ck, cn, cok := store.ScanPlainJSONKey(b, i)
						if !cok {
							return u, credits, false
						}
						i = store.SkipJSONSpace(b, cn)
						if i >= len(b) || b[i] != ':' {
							return u, credits, false
						}
						i = store.SkipJSONSpace(b, i+1)
						switch string(ck) {
						case "ephemeral_5m_input_tokens":
							i, cok = store.ParseJSONPlainInt(b, i, &creation.Ephemeral5m)
						case "ephemeral_1h_input_tokens":
							i, cok = store.ParseJSONPlainInt(b, i, &creation.Ephemeral1h)
						default:
							if store.EqFoldASCIIStr(ck, "ephemeral_5m_input_tokens") || store.EqFoldASCIIStr(ck, "ephemeral_1h_input_tokens") {
								return u, credits, false
							}
							i, cok = store.SkipStrictJSONVal(b, i, 2)
						}
						if !cok {
							return u, credits, false
						}
						i = store.SkipJSONSpace(b, i)
						if i >= len(b) {
							return u, credits, false
						}
						if b[i] == ',' {
							i = store.SkipJSONSpace(b, i+1)
							continue
						}
						if b[i] == '}' {
							i++
							break
						}
						return u, credits, false
					}
				}
				u.Creation = &creation
			} else {
				return u, credits, false
			}
		case "credits":
			if !allowCredits {
				i, ok = store.SkipStrictJSONVal(b, i, 1)
				if !ok {
					return u, credits, false
				}
				break
			}
			if i+4 <= len(b) && string(b[i:i+4]) == "null" {
				i += 4
				break
			}
			end, nok := store.SkipStrictJSONNumber(b, i)
			if !nok {
				return u, credits, false
			}
			v, err := strconv.ParseFloat(string(b[i:end]), 64)
			if err != nil {
				return u, credits, false
			}
			credits = ccNum{V: v, Set: true}
			i = end
		default:
			if store.EqFoldASCIIStr(key, "input_tokens") ||
				store.EqFoldASCIIStr(key, "output_tokens") ||
				store.EqFoldASCIIStr(key, "cache_read_input_tokens") ||
				store.EqFoldASCIIStr(key, "cache_creation_input_tokens") ||
				store.EqFoldASCIIStr(key, "cache_creation") ||
				(allowCredits && store.EqFoldASCIIStr(key, "credits")) {
				return u, credits, false
			}
			i, ok = store.SkipStrictJSONVal(b, i, 1)
			if !ok {
				return u, credits, false
			}
		}
		if dst != nil {
			i, ok = store.ParseJSONPlainInt(b, i, dst)
			if !ok {
				return u, credits, false
			}
		}
		i = store.SkipJSONSpace(b, i)
		if i >= len(b) {
			return u, credits, false
		}
		if b[i] == ',' {
			i = store.SkipJSONSpace(b, i+1)
			continue
		}
		if b[i] == '}' {
			return u, credits, store.SkipJSONSpace(b, i+1) == len(b)
		}
		return u, credits, false
	}
}
