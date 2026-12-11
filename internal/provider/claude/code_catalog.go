package claude

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"sync"

	"github.com/yetone/magpie/internal/platform/filememo"
)

// Catalog is what one model-catalog file says of an account's models.
type Catalog struct {
	// at is when Claude Code fetched it (fetchedAt), in ms
	At     float64
	Models []Extra
}

func ParseClaudeCatalog(b []byte) (Catalog, error) {
	var raw struct {
		Version   int     `json:"version"`
		FetchedAt float64 `json:"fetchedAt"`
		Catalog   *struct {
			Surface string `json:"surface"`
			Config  *struct {
				Models []struct {
					ID    string `json:"id"`
					Name  string `json:"name"`
					Badge struct {
						Message string `json:"message"`
					} `json:"badge"`
					Runtime struct {
						MaxInput     int      `json:"max_input_tokens"`
						MaxOutput    int      `json:"max_output_tokens"`
						Efforts      []string `json:"effort_levels"`
						Capabilities []string `json:"capabilities"`
					} `json:"runtime"`
				} `json:"models"`
			} `json:"config"`
		} `json:"catalog"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return Catalog{}, err
	}
	// another version's or surface's file is a shape not known here: unknown,
	// never "no models"
	if raw.Version != 2 || raw.Catalog == nil || raw.Catalog.Surface != "cc" || raw.Catalog.Config == nil {
		return Catalog{}, errors.New("not a version-2 Claude Code model catalog")
	}
	out := Catalog{At: raw.FetchedAt}
	seen := map[string]bool{}
	for _, m := range raw.Catalog.Config.Models {
		id := APIID(m.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		r := m.Runtime
		out.Models = append(out.Models, Extra{
			Id: id, Name: strings.TrimSpace(m.Name),
			Context: max(r.MaxInput, 0), Output: max(r.MaxOutput, 0),
			Efforts: slices.Clip(r.Efforts), Images: slices.Contains(r.Capabilities, "mm_images"),
			Credits: strings.EqualFold(strings.TrimSpace(m.Badge.Message), "Requires usage credits"),
		})
	}
	return out, nil
}

// CatalogName is the file Claude Code keeps the account's catalog
// in; "" when the account isn't known.
func CatalogName(org, account string) string {
	if org == "" || account == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(account))
	return org + "-" + hex.EncodeToString(sum[:])[:12] + "-cc.json"
}

// goodReads are the last parse of each file read through ReadKeepingGood.
var goodReads sync.Map

type goodKey struct{ kind, path string }

// ReadKeepingGood is filememo.Read of path, with a file that doesn't
// parse now (Claude Code halfway through writing it) taken as what it
// said last, never as one with nothing in it; a file gone is gone.
func ReadKeepingGood[T any](kind, path string, parse func([]byte) (T, error)) (T, bool) {
	k := goodKey{kind, path}
	v, err := filememo.Read(kind, path, parse)
	if err == nil {
		goodReads.Store(k, v)
		return v, true
	}
	if errors.Is(err, fs.ErrNotExist) {
		goodReads.Delete(k)
		var zero T
		return zero, false
	}
	if g, ok := goodReads.Load(k); ok {
		return g.(T), true
	}
	var zero T
	return zero, false
}

// WithCatalog is m with the models its account's catalog offers that its
// .claude.json doesn't name. m is filememo's shared value: it is copied,
// never changed.
func (m CodeModels) WithCatalog(c Catalog) CodeModels {
	m.Extra = slices.Clone(m.Extra)
	for _, x := range c.Models {
		if i := slices.IndexFunc(m.Extra, func(e Extra) bool { return e.Id == x.Id }); i >= 0 {
			if m.Extra[i].Name == "" {
				m.Extra[i].Name = x.Name
			}
			e := &m.Extra[i]
			e.Context, e.Output, e.Efforts, e.Images, e.Credits = x.Context, x.Output, x.Efforts, x.Images, x.Credits
			continue
		}
		m.Extra = append(m.Extra, x)
	}
	m.At = max(m.At, c.At)
	return m
}
