package mcpserver

import (
	"fmt"
	"slices"
	"strings"
)

// MediaModelMethod is the image MCP server's JSON-RPC method, not a tool,
// that the stdio Magpie Image server asks which model a call's model
// argument stands for: {"tool": …, "model": …} → {"model": provider/model},
// or an error naming those it may be.
const MediaModelMethod = "magpie/media_model"

// mediaEnumMost is the most models a tool's schema lists as its model's
// enum; more are described instead, and named in full by the error an
// unknown one gets.
const mediaEnumMost = 40

// ImageModel is a model magpie draws with, as an agent's own list of
// image models names it (Pi's, internal/agent/pi_extension.go).
type ImageModel struct {
	ID     string // provider/model, what /v1/images takes as model
	Name   string // as the agent's list names its chat models (provider.LabelsFor)
	Images bool   // it takes images as input too
}

// MediaModelProp is the model argument's schema: the models shown, as an
// enum while they are few.
func MediaModelProp(video bool, shown []string, def string) map[string]any {
	what := "image"
	if video {
		what = "video"
	}
	d := "The " + what + " model to use, as provider/model."
	switch {
	case def == "":
		d += " Leave it out: none is set up in Magpie."
	case video:
		d += " Leave it out to use the video model set up in Magpie (now " + def + ")."
	default:
		d += " Leave it out to use the one set in Magpie (Extensions → MCP → Built-in tools → Image generation; now " + def + ")."
	}
	prop := map[string]any{"type": "string"}
	switch n := len(shown); {
	case n > mediaEnumMost:
		d += fmt.Sprintf(" One of the %d %s models set up in Magpie, such as %s; an unknown one is refused with the full list.", n, what, strings.Join(shown[:3], ", "))
	case n > 0:
		prop["enum"] = slices.Clone(shown)
	case def != "":
		d += " No other can be picked here."
	}
	prop["description"] = d
	return prop
}
