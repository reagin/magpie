package gateway

import (
	"net/http"

	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/picture"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
)

// A model that sees an image from the user may still take a tool's output
// as text alone: a screenshot a tool returned, in a Responses
// function_call_output, was answered 400 "Only text tool outputs are
// supported", and every later turn of the session failed the same way,
// the screenshot being in its history. Its list or models.dev says it
// sees, so nothing omitted the tool's image, and the words are not the
// ones imageRefused reads as a model turning an image away.
//
// Such a refusal (toolImageRefused) on a try whose body held a tool's
// image is remembered for the provider's model while the server runs
// (refuseToolImages), as a refused image is (refuseSight), and the same
// model is asked again at once with each tool's images in a user turn
// after its output (wire.ToolImagesAsUserTurn), where the model sees
// them. Every later request to it goes that way from the start. A model
// that turns them away there too takes no image at all, which
// imageRefused reads, and it is given them omitted.

// toolImageRefusedWords are a vendor's words for a tool output that may
// hold text alone: "Only text tool outputs are supported", and the same
// said of a tool result or tool message. Two more are the same refusal in
// other words, each from a report that the image went through in a user
// turn: "Requests ending with a model turn are not supported" (a Gemini
// behind a Responses API, which takes a tool's image as part of the
// model's turn) and "input/N/output: must be string" (a validator on a
// function_call_output holding a lone image). Each is read only on a try
// whose body held a tool's image (picture.HasToolImage).
var toolImageRefusedWords = lazyre.New(`(?i)only text tool (?:outputs?|results?|messages?|content) (?:is |are )?(?:supported|allowed|accepted)|tool (?:outputs?|results?|messages?)(?: content)? (?:must|can only|may only) (?:be|contain) (?:plain )?text\b|only text (?:content |parts? )?(?:is |are )?(?:supported|allowed|accepted) in tool (?:outputs?|results?|messages?)|requests ending with a model turn are not supported|\binput/\d+/output: must be string\b`)

// toolImageRefused is whether a failure was the vendor turning away an
// image in a tool's output, not every image (imageRefused).
func toolImageRefused(status int, body []byte) bool {
	switch status {
	case http.StatusBadRequest, http.StatusUnsupportedMediaType, http.StatusUnprocessableEntity:
	default:
		return false
	}
	return toolImageRefusedWords.Match(failwords.Of(body))
}

// refuseToolImages records that pid's model turned away an image in a
// tool's output (Server.toolBlind).
func (s *Server) refuseToolImages(pid, model string) { s.toolBlind.Store(pid+"/"+model, true) }

// toolImagesRefused is whether pid's model turned away an image in a
// tool's output (refuseToolImages).
func (s *Server) toolImagesRefused(pid, model string) bool {
	_, ok := s.toolBlind.Load(pid + "/" + model)
	return ok
}

// toolImagesAsUserTurn is body with each tool's images moved into user
// content after its output (wire.ToolImagesAsUserTurn), or body when it
// has no tool's image.
func toolImagesAsUserTurn(proto provider.Protocol, body []byte) []byte {
	if !picture.HasToolImage(proto, body) {
		return body
	}
	return wire.ToolImagesAsUserTurn(proto, body)
}
