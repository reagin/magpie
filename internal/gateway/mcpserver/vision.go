package mcpserver

import (
	"fmt"
	"slices"
	"strings"
)

// VisionPath is where the vision MCP server is served: image and video
// recognition.
const VisionPath = "/mcp/magpie/vision"

const (
	VisionTool      = "analyze_image"
	VideoVisionTool = "analyze_video"
)

// VisionBody is how long a message to the server may be: an image, or a
// video up to VideoFileMax, is sent in it as a data URL.
const VisionBody = 32 << 20

// VideoFileMax is the largest video the tool sends the model itself, from
// a file or a data URL: a video at a URL is sent as its URL, for the
// model's vendor to fetch.
const VideoFileMax = 20 << 20

// VideoTypes are the videos the tool reads from a file, by extension.
var VideoTypes = map[string]string{
	".mp4":  "video/mp4",
	".m4v":  "video/mp4",
	".mov":  "video/quicktime",
	".webm": "video/webm",
	".mpeg": "video/mpeg",
	".mpg":  "video/mpeg",
	".avi":  "video/x-msvideo",
	".mkv":  "video/x-matroska",
	".3gp":  "video/3gpp",
	".flv":  "video/x-flv",
	".wmv":  "video/x-ms-wmv",
}

// VideoSystem is what the model is told when the agent asks nothing in
// particular of a video, VideoAskSystem when it does.
const VideoSystem = `You watch a video for an AI agent that cannot see it, and describe it so the agent can act on it without watching.
- Say what happens in order, with timestamps (0:12) for each scene, action or change.
- Transcribe on-screen text exactly as written: code, terminal output, UI labels, captions, numbers.
- Note speech and sounds when you can hear them.
- Say so when something can't be made out; don't guess.
No preamble.`

const VideoAskSystem = `You watch a video for an AI agent that cannot see it, and answer what it asks about the video from what the video shows.
- Point to the moments you answer from, with timestamps (0:12).
- Transcribe text exactly as written wherever the answer needs it: code, terminal output, error messages, UI labels, numbers.
- Say so when what is asked can't be made out or isn't in the video; don't guess.
No preamble.`

// VideoVisionSchema is analyze_video's input: model is its model
// argument (SeerModelProp).
func VideoVisionSchema(model map[string]any) map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"video": map[string]any{
				"type":        "string",
				"description": "The video (mp4, mov, webm and other common formats): an absolute path to a file on the computer magpie runs on, a file sent with the MCP router's upload_file (magpie-upload:<id>) or a data URL (data:video/mp4;base64,...), up to 20 MB; or an http(s) URL, which the model's vendor downloads itself (some take only their own storage or YouTube).",
			},
			"prompt": map[string]any{
				"type":        "string",
				"description": "What to find out about the video, such as what happens from 1:20 to 1:45. Without it the video is described in full, scene by scene with timestamps.",
			},
			"model":  model,
			"effort": EffortProp(),
		},
		"required": []string{"video"},
	}
}

// VisionFileMax is the largest image file the tool reads from a path.
const VisionFileMax = 20 << 20

// VisionAskSystem is what the model is told when the agent asks something
// of the image, in place of visionSystem's full description.
const VisionAskSystem = `You look at an image for an AI agent that cannot see it, and answer what it asks about the image from what the image shows.
- Transcribe text exactly as written wherever the answer needs it: code, terminal output, error messages, UI labels, numbers.
- Say so when what is asked can't be read or isn't in the image; don't guess.
No preamble.`

// VisionSchema is analyze_image's input: model is its model argument
// (SeerModelProp).
func VisionSchema(model map[string]any) map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"image": map[string]any{
				"type":        "string",
				"description": "The image: an absolute path to an image file on the computer magpie runs on (PNG, JPEG, GIF or WebP), a file sent with the MCP router's upload_file (magpie-upload:<id>), an http(s) URL, or a data URL (data:image/png;base64,...).",
			},
			"prompt": map[string]any{
				"type":        "string",
				"description": "What to find out about the image. Without it the image is described in full: its text transcribed, its layout, charts and diagrams.",
			},
			"model":  model,
			"effort": EffortProp(),
		},
		"required": []string{"image"},
	}
}

// Efforts are the reasoning levels the vision tools' effort takes.
var Efforts = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}

// EffortProp is the vision tools' effort argument.
func EffortProp() map[string]any {
	return map[string]any{
		"type":        "string",
		"enum":        Efforts,
		"description": "How hard the model thinks before it answers, fitted to the levels it has: higher for dense charts, small text or a hard question, lower to answer sooner. Default: the level set in Magpie, else the model's own.",
	}
}

// SeerModelProp is the vision tools' model argument: the models that see
// images (video) shown, as an enum while they are few, and def, the one
// looked with when it is left out.
func SeerModelProp(video bool, shown []string, def string) map[string]any {
	what, row := "images", "Image recognition"
	if video {
		what, row = "video", "Video recognition"
	}
	d := "The model to look with, as provider/model: one that takes " + what + "."
	if def != "" {
		d += " Leave it out to use the one set in Magpie (Extensions → MCP → Built-in tools → " + row + "; now " + def + ")."
	}
	prop := map[string]any{"type": "string"}
	switch n := len(shown); {
	case n > mediaEnumMost:
		d += fmt.Sprintf(" One of the %d set up in Magpie, such as %s; an unknown one is refused with the full list.", n, strings.Join(shown[:3], ", "))
	case n > 0:
		prop["enum"] = slices.Clone(shown)
	}
	prop["description"] = d
	return prop
}
