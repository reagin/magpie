package gateway

// A group's classifier can be shown the user's image (Group.ClassifyImage):
// "what's wrong in this screenshot" says little by its words, and a
// classifier told only that an image came with it (imagesNote) judges it
// blind. Off by default: the classifier then reads text alone, at no image
// tokens, and no image of the user's goes to the classifier's provider.
//
// When it is on, the first image the message sends inline goes, made small
// as Switchyard's judge has it (384 px on the long side), and only to a
// classifier that takes images (classifierSees). An image sent by link is
// not fetched for it, and a decision model (Jev, OpenAI's Decisions API)
// is still told the count alone.

import (
	"strings"

	"github.com/yetone/magpie/internal/gateway/classify"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/picture"
	"github.com/yetone/magpie/internal/provider"
)

// saidThumb is the first image the user's message the classifier is asked
// about sends inline (saidImages' message), made small (classify.Thumb), as
// a data URL; "" when it sends none or that one can't be read.
func saidThumb(req *Request) string {
	at, _ := lastSaid(req, len(req.Messages))
	if at < 0 {
		return ""
	}
	for _, p := range req.Messages[at].Parts {
		if p.Kind != ir.Image || p.Data == "" {
			continue
		}
		data := p.Data
		if ref, ok := strings.CutPrefix(data, picture.Ref); ok {
			// a picture a lean body kept apart (picture.Lean)
			if data, ok = picture.KeptOf(ref); !ok {
				return ""
			}
		}
		return classify.Thumb(p.MediaType, data)
	}
	return ""
}

// classifierSees is whether model, a classifier asked in words, takes
// images: the user's answer for it first (provider.SetModelImage), then
// its provider's list, then the catalog. One that turned an image away
// since magpie started (sightRefused) doesn't, and one nothing says
// anything of is taken not to: the image then stays here, and it is told
// how many there are, as it is when the group sends none.
func (s *Server) classifierSees(model string) bool {
	p, m, ok := provider.Resolve(model)
	if !ok {
		return false
	}
	if s.sightRefused(p.ID, m) {
		return false
	}
	if v, ok := provider.ImageOverride(p.ID, m); ok {
		return v
	}
	for _, am := range p.Available() {
		if am.ID == m && am.ImageInput != nil {
			return *am.ImageInput
		}
	}
	e, ok := provider.ServedEntryOf(p.ID + "/" + m)
	return ok && e.Images
}
