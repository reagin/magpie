package mcpserver

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// An agent on another computer than magpie's can't give magpie's tools a
// file by its path, and a data URL of a video or a recording is far too
// long for a model to write out as an argument. upload_file, a tool of the
// router's and of each of magpie's own servers whose tools read a file,
// for such an agent, hands out a URL the agent's own computer sends the
// file to (curl -T), and the reference the tools then take in place of
// the path. In Docker every agent is such an agent.

// UploadTool is the tool that hands out an upload URL.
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
// tools that read one does (UploadLimits).
const UploadMax = max(AudioFileMax, VideoFileMax, VisionFileMax)

// UploadKeep is how long an upload URL takes its file, and how long the
// file is kept for the tools once sent.
const UploadKeep = time.Hour

// UploadLimits is how large a file each kind of tool reads, as the
// upload's text says it.
func UploadLimits() string {
	return fmt.Sprintf("images up to %d MB, videos up to %d MB, audio up to %d MB", VisionFileMax>>20, VideoFileMax>>20, AudioFileMax>>20)
}

// FileTools are the tools of magpie's own servers that read a file, by
// path, URL or upload reference.
var FileTools = []string{VisionTool, VideoVisionTool, SpeechToTextTool, GenerateImageTool, GenerateVideoTool}

// UploadServers are magpie's own servers whose tools read a file: the
// router gives upload_file beside any of their tools.
var UploadServers = []string{"magpie-vision", "magpie-speech", ImageServerName}

// UploadsFor is whether the router's tools (named <server>__<tool>) are
// any of UploadServers' FileTools.
func UploadsFor(names []string) bool {
	for _, n := range names {
		for _, s := range UploadServers {
			if tool, ok := strings.CutPrefix(n, s+HubSep); ok && slices.Contains(FileTools, tool) {
				return true
			}
		}
	}
	return false
}

// ReadsFiles is whether tools, a server's tools/list, has one of
// FileTools: the server gives upload_file beside it.
func ReadsFiles(tools []any) bool {
	for _, t := range tools {
		if m, ok := t.(map[string]any); ok {
			if name, _ := m["name"].(string); slices.Contains(FileTools, name) {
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
		"name":  UploadTool,
		"title": "Upload a file",
		"description": pre + "Gives a file on your computer to magpie's tools that read one (analyze_image, analyze_video, speech_to_text, generate_image's and generate_video's images), which can't read your files by their path: magpie runs on another computer. " +
			"Call it, send the file to the upload_url it answers with the command it gives (curl -T <file> '<upload_url>'), then give those tools the file's reference (magpie-upload:<id>) where they take a path. " +
			"Each upload URL takes one file within an hour (" + UploadLimits() + "); the file is kept for an hour after it is sent, for this key alone.",
		"inputSchema": json.RawMessage(`{"type":"object","properties":{` +
			`"name":{"type":"string","description":"The file's name, such as clip.mp4: its extension tells its type"}` +
			`}}`),
		"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": false, "openWorldHint": false},
	}
}

// SniffMedia is the type of a file's bytes b, as http.DetectContentType
// reads it with what it misses of video and audio: QuickTime (.mov),
// MPEG-4 audio (.m4a), 3GP, Matroska, FLAC and an MP3 with no ID3 tag.
func SniffMedia(b []byte) string {
	if len(b) >= 12 && string(b[4:8]) == "ftyp" {
		switch brand := string(b[8:12]); {
		case brand == "qt  ":
			return "video/quicktime"
		case brand == "M4A " || brand == "M4B " || brand == "M4P ":
			return "audio/mp4"
		case strings.HasPrefix(brand, "3gp") || strings.HasPrefix(brand, "3g2"):
			return "video/3gpp"
		}
		return "video/mp4"
	}
	switch {
	case len(b) >= 4 && string(b[:4]) == "\x1a\x45\xdf\xa3":
		if bytes.Contains(b[:min(len(b), 64)], []byte("webm")) {
			return "video/webm"
		}
		return "video/x-matroska"
	case len(b) >= 4 && string(b[:4]) == "fLaC":
		return "audio/flac"
	case len(b) >= 2 && b[0] == 0xff && b[1]&0xe0 == 0xe0 && b[1]&0x06 != 0:
		return "audio/mpeg"
	}
	mt, _, _ := strings.Cut(http.DetectContentType(b), ";")
	return mt
}
