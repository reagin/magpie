package mcpserver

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

var VideoVisionSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"video": map[string]any{
			"type":        "string",
			"description": "The video (mp4, mov, webm and other common formats): an absolute path to a file on the computer magpie runs on or a data URL (data:video/mp4;base64,...), up to 20 MB; or an http(s) URL, which the model's vendor downloads itself (some take only their own storage or YouTube).",
		},
		"prompt": map[string]any{
			"type":        "string",
			"description": "What to find out about the video. Without it the video is described in full, scene by scene with timestamps.",
		},
	},
	"required": []string{"video"},
}

// VisionFileMax is the largest image file the tool reads from a path.
const VisionFileMax = 20 << 20

// VisionAskSystem is what the model is told when the agent asks something
// of the image, in place of visionSystem's full description.
const VisionAskSystem = `You look at an image for an AI agent that cannot see it, and answer what it asks about the image from what the image shows.
- Transcribe text exactly as written wherever the answer needs it: code, terminal output, error messages, UI labels, numbers.
- Say so when what is asked can't be read or isn't in the image; don't guess.
No preamble.`

var VisionSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"image": map[string]any{
			"type":        "string",
			"description": "The image: an absolute path to an image file on this computer (PNG, JPEG, GIF or WebP), an http(s) URL, or a data URL (data:image/png;base64,...).",
		},
		"prompt": map[string]any{
			"type":        "string",
			"description": "What to find out about the image. Without it the image is described in full: its text transcribed, its layout, charts and diagrams.",
		},
	},
	"required": []string{"image"},
}
