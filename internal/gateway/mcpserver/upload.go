package mcpserver

import (
	"encoding/json"
	"strings"
	"time"
)

// An agent on another computer than magpie's can't give magpie's tools a
// file by its path, and a data URL of a video or a recording is far too
// long for a model to write out as an argument. upload_file, a tool of the
// router's for such an agent, hands out a URL the agent's own computer
// sends the file to (curl -T), and the reference the tools then take in
// place of the path.

// UploadTool is the router's tool that hands out an upload URL.
const UploadTool = "upload_file"

// UploadPath is where uploaded files are sent: UploadPath<id>?t=<token>.
const UploadPath = "/mcp/magpie/uploads/"

// UploadTokenParam is the query parameter of an upload URL that holds its
// one-time token.
const UploadTokenParam = "t"

// UploadRef is what a file sent to an upload URL is given to a tool as:
// UploadRef<id>.
const UploadRef = "magpie-upload:"

// UploadMax is the largest file an upload URL takes: the most any of the
// tools that read one does (speech_to_text's AudioFileMax).
const UploadMax = AudioFileMax

// UploadKeep is how long an upload URL takes its file, and the file is
// kept for the tools after.
const UploadKeep = time.Hour

// UploadServers are magpie's own servers whose tools read a file: the
// router gives upload_file beside any of their tools.
var UploadServers = []string{"magpie-vision", "magpie-speech", ImageServerName}

// UploadsFor is whether the router's tools (named <server>__<tool>) are
// any of UploadServers'.
func UploadsFor(names []string) bool {
	for _, n := range names {
		for _, s := range UploadServers {
			if strings.HasPrefix(n, s+HubSep) {
				return true
			}
		}
	}
	return false
}

// UploadSpec is upload_file as tools/list gives it, its description after
// where.
func UploadSpec(where string) map[string]any {
	pre := ""
	if where != "" {
		pre = "[" + where + "] "
	}
	return map[string]any{
		"name": UploadTool,
		"description": pre + "Gives a file on your computer to magpie's tools that read one (analyze_image, analyze_video, speech_to_text, generate_image's and generate_video's images), which can't read your files by their path: magpie runs on another computer. " +
			"Call it, send the file to the upload_url it answers with the command it gives (curl -T <file> '<upload_url>'), then give those tools the file's reference (magpie-upload:<id>) where they take a path. " +
			"Each upload URL takes one file, up to 25 MB, within an hour; the file is kept for an hour, for this key alone.",
		"inputSchema": json.RawMessage(`{"type":"object","properties":{` +
			`"name":{"type":"string","description":"The file's name, such as clip.mp4: its extension tells its type"}` +
			`}}`),
	}
}
