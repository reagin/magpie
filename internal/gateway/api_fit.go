package gateway

import (
	"slices"
	"sort"
	"time"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// apiRefused is the unfit mark of an API a provider refused whatever the
// model (catalog.APIRefused): no model of it is asked there again.
const apiRefused = "\x01api"

// markAPI marks proto unfit for every model of p when its refusal was of
// the API itself, not of model on it.
func (s *Server) markAPI(providerID string, proto provider.Protocol, status int, body []byte) {
	if catalog.APIRefused(status, body) {
		s.markUnfit(providerID, apiRefused, proto)
	}
}

// fits reports whether the provider hasn't turned model away from proto.
func (s *Server) fits(providerID, model string, proto provider.Protocol) bool {
	key := providerID + "\x00" + model + "\x00" + string(proto)
	s.mu.Lock()
	defer s.mu.Unlock()
	if until, ok := s.unfitUntil[key]; ok && !time.Now().Before(until) {
		delete(s.unfit, key)
		delete(s.unfitUntil, key)
	}
	return !s.unfit[key]
}

func (s *Server) markUnfit(providerID, model string, proto provider.Protocol) {
	key := providerID + "\x00" + model + "\x00" + string(proto)
	s.mu.Lock()
	s.unfit[key] = true
	delete(s.unfitUntil, key)
	s.mu.Unlock()
}

// noChannelKeep is how long a relay's "no channel" for a model on one API
// keeps it off that API (catalog.NoChannel, noChannelElsewhere).
const noChannelKeep = 5 * time.Minute

// markNoChannel marks model unfit on proto for noChannelKeep. New API's
// 503 "暂无可用渠道" is a channel's state for now as often as an API with
// no channel for the model: senlinzhiyan's relay had none for
// claude-opus-5-5 for a minute, and every Opus turn after went to its
// Gemini URL, which answered 500 "not implemented", for 12 hours until
// magpie restarted (#9076). Asked there again after a while, a relay with
// no channel there for good says so again and costs one ask. A mark kept
// for good (a wrong endpoint) stays so.
func (s *Server) markNoChannel(providerID, model string, proto provider.Protocol) {
	key := providerID + "\x00" + model + "\x00" + string(proto)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ends := s.unfitUntil[key]; s.unfit[key] && !ends {
		return
	}
	if s.unfitUntil == nil {
		s.unfitUntil = make(map[string]time.Time)
	}
	s.unfit[key] = true
	s.unfitUntil[key] = time.Now().Add(noChannelKeep)
}

// usable lists the protocols p speaks that model is served on, as far as
// the provider says and hasn't turned it away, preferred first: Chat
// Completions, which every OpenAI-compatible vendor serves alike, except
// for OpenAI's own models where their makers serve them, whose newest are
// Responses-first (and some Responses-only), and Claude where Anthropic's
// Messages API is served, which alone keeps its cache_control and
// thinking (#997).
func (s *Server) usable(p provider.Provider, model string) []provider.Protocol {
	apis := p.APIs(model)
	var out []provider.Protocol
	for _, proto := range p.Speaks() {
		if s.fits(p.ID, model, proto) && s.fits(p.ID, apiRefused, proto) && (apis == nil && !p.NamedOnlyOn(proto) || slices.Contains(apis, proto)) {
			out = append(out, proto)
		}
	}
	if p.ResponsesFirst(model) {
		sort.SliceStable(out, func(i, j int) bool { return out[i] == provider.Responses && out[j] != provider.Responses })
	}
	if p.MessagesFirst(model) {
		sort.SliceStable(out, func(i, j int) bool { return out[i] == provider.Anthropic && out[j] != provider.Anthropic })
	}
	// a remote magpie's model is translated to the API that magpie asks it
	// on best, so it isn't translated there a second time
	if pr := p.RemotePrefers(model); pr != "" {
		sort.SliceStable(out, func(i, j int) bool { return out[i] == pr && out[j] != pr })
	}
	if p.IsPlugin() && len(apis) > 1 {
		// a plugin's model is translated to its own API, the first it
		// lists: the others its vendor serves it on (Open Design's) take a
		// client's request as it was sent, and are no default
		own := apis[0]
		sort.SliceStable(out, func(i, j int) bool { return out[i] == own && out[j] != own })
	}
	return out
}
