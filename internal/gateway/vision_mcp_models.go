package gateway

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/provider"
)

// The model analyze_image or analyze_video looks with when its model
// argument names one: a model that takes images (video) and that the
// caller's gateway key may use. Left out, it is the one picked in
// Settings (seer, videoSeer), as magpie's own side calls use.

// seerModels are the models that take images (video, for video) magpie
// may look with, each provider's newest first, and the one it looks with
// when none is named.
func seerModels(video bool) (all []string, def string) {
	if video {
		def, _ = videoSeer()
		return VideoSeers(), def
	}
	def, _ = seer()
	for _, e := range provider.NewestFirst(provider.Served()) {
		if e.Group == "" && e.Provider != nil && e.Provider.Ready() && !e.Provider.DecideOnly() && e.Images && (e.ImageInput == nil || *e.ImageInput) && !slices.Contains(all, e.ID) {
			all = append(all, e.ID)
		}
	}
	return all, def
}

// seerModelsFor are seerModels less those r's caller's key may not use.
func seerModelsFor(r *http.Request, video bool) (shown []string, def string) {
	all, def := seerModels(video)
	who, held := keyListHolds(r)
	if !held {
		return all, def
	}
	for _, m := range all {
		if allows(who, m) {
			shown = append(shown, m)
		}
	}
	return shown, def
}

// seerModelProp is the model argument of a vision tool as r's caller is
// given it.
func seerModelProp(r *http.Request, video bool) map[string]any {
	shown, def := seerModelsFor(r, video)
	return mcpserver.SeerModelProp(video, shown, def)
}

// seerFor is the model asked of tool stands for: one r's caller may look
// with, by its whole id or by a bare id only one of them has; else an
// error that names them.
func seerFor(r *http.Request, tool, asked string, video bool) (string, error) {
	shown, _ := seerModelsFor(r, video)
	asked = strings.TrimSpace(asked)
	if slices.Contains(shown, asked) {
		return asked, nil
	}
	var bare []string
	for _, m := range shown {
		if _, id, _ := strings.Cut(m, "/"); strings.EqualFold(id, asked) {
			bare = append(bare, m)
		}
	}
	if len(bare) == 1 {
		return bare[0], nil
	}
	what := "images"
	if video {
		what = "video"
	}
	if len(shown) == 0 {
		return "", mcpserver.SearchError(fmt.Sprintf("%s can't look with %s: no model that takes %s may be used with this key; leave model out to use the one set in magpie", tool, asked, what))
	}
	return "", mcpserver.SearchError(fmt.Sprintf("%s can't look with %s: it takes a model that takes %s, one of %s; or leave model out to use the one set in magpie", tool, asked, what, strings.Join(shown, ", ")))
}

// effortArg is a vision tool's effort argument as asked ("" when it is
// left out), or the error it is refused with.
func effortArg(asked string) (string, error) {
	asked = strings.ToLower(strings.TrimSpace(asked))
	if asked == "" || slices.Contains(mcpserver.Efforts, asked) {
		return asked, nil
	}
	return "", mcpserver.SearchError(fmt.Sprintf("effort is one of %s, not %q", strings.Join(mcpserver.Efforts, ", "), asked))
}
