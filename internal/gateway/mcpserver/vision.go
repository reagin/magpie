package mcpserver

// VisionMCPPath is where the image recognition MCP server is served.
const VisionMCPPath = "/mcp/magpie/vision"

const VisionMCPTool = "analyze_image"

// VisionMCPBody is how long a message to the server may be: an image is
// sent in it as a data URL.
const VisionMCPBody = 32 << 20

// VisionFileMax is the largest image file the tool reads from a path.
const VisionFileMax = 20 << 20

// VisionAskSystem is what the model is told when the agent asks something
// of the image, in place of visionSystem's full description.
const VisionAskSystem = `You look at an image for an AI agent that cannot see it, and answer what it asks about the image from what the image shows.
- Transcribe text exactly as written wherever the answer needs it: code, terminal output, error messages, UI labels, numbers.
- Say so when what is asked can't be read or isn't in the image; don't guess.
No preamble.`

var VisionMCPSchema = map[string]any{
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
