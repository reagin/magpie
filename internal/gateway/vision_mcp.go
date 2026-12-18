package gateway

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/provider"
)

// magpie's image recognition, the model that describes images to a model
// that can't see them (seer: Settings › Models › Image recognition, else
// AutoVision's), is also an MCP server of its own beside the web search's
// (JonahFu on X), so an agent on a model that can't see, or any agent at
// all, can mount it as an analyze_image tool: Streamable HTTP at
// VisionMCPPath, served and guarded as SearchMCPPath is (serveMCP), a
// gateway key's limit holding each look (reserveFor). Its analyze_video
// watches a video the same way (video_vision.go).

const visionTitle = "Magpie Vision"

func (s *Server) visionMCP(w http.ResponseWriter, r *http.Request) {
	s.serveMCP(w, r, "magpie's vision", "magpie-vision", mcpserver.VisionBody, builtinGated(s.visionMCPCall))
}

// visionTools are the vision server's tools that are on now (ownToolOn),
// as tools/list gives them to r's caller: the models each may be asked
// to look with are those its key may use.
func visionTools(r *http.Request) []any {
	tools := []any{}
	if ownToolOn(mcpserver.VisionTool) {
		tools = append(tools, map[string]any{
			"name":         mcpserver.VisionTool,
			"title":        "Analyze image",
			"description":  "Looks at an image and answers in text: what the prompt asks of it, or, with no prompt, a full description with all its text transcribed. Use it to read screenshots, error dialogs, charts, diagrams and photos when you can't see images yourself.",
			"inputSchema":  mcpserver.VisionSchema(seerModelProp(r, false)),
			"outputSchema": mcpserver.MediaResultSchema,
			"annotations":  map[string]any{"readOnlyHint": true, "openWorldHint": false},
		})
	}
	if ownToolOn(mcpserver.VideoVisionTool) {
		tools = append(tools, map[string]any{
			"name":         mcpserver.VideoVisionTool,
			"title":        "Analyze video",
			"description":  "Watches a video and answers in text: what the prompt asks of it, or, with no prompt, what happens scene by scene with timestamps and its on-screen text. Use it for screen recordings, bug repros, demos and clips you can't watch yourself. A long video answers with an id to wait on with " + mcpserver.JobResultTool + ".",
			"inputSchema":  mcpserver.VideoVisionSchema(seerModelProp(r, true)),
			"outputSchema": mcpserver.MediaResultSchema,
			"annotations":  map[string]any{"readOnlyHint": true, "openWorldHint": true},
		})
	}
	return tools
}

// visionMCPCall answers one request: its result, or its JSON-RPC error.
func (s *Server) visionMCPCall(r *http.Request, m mcpserver.Message) (any, map[string]any) {
	switch m.Method {
	case "initialize":
		return map[string]any{
			"protocolVersion": mcpserver.Version(m),
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "magpie-vision", "title": visionTitle, "version": Version},
			"instructions":    "analyze_image looks at an image with the model magpie describes images with (Extensions → MCP → Built-in tools → Image recognition) and answers in text: for a model or agent that can't see images, or to read a screenshot, chart or diagram. analyze_video watches a video with the model picked in Built-in tools → Video recognition and answers in text.",
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		// each tool while a model sees (ownToolOn)
		tools := visionTools(r)
		if len(tools) > 0 {
			tools = append(tools, mcpserver.JobResultSpec())
		}
		return map[string]any{"tools": withUploads(r, tools)}, nil
	case "tools/call":
		name, args, rpcErr := mcpserver.CallParams(m.Params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		if uploadsCall(r, name, visionTools(r)) {
			return s.uploadMCPCall(r, args), nil
		}
		var a struct {
			ID     string `json:"id"`
			Image  string `json:"image"`
			Video  string `json:"video"`
			Prompt string `json:"prompt"`
			Model  string `json:"model"`
			Effort string `json:"effort"`
		}
		switch name {
		case mcpserver.VisionTool, mcpserver.VideoVisionTool, mcpserver.JobResultTool:
		default:
			return nil, map[string]any{"code": -32602, "message": "unknown tool " + name + ": this server has " + mcpserver.VisionTool + ", " + mcpserver.VideoVisionTool + " and " + mcpserver.JobResultTool}
		}
		if err := json.Unmarshal(args, &a); err != nil {
			return mcpserver.BadArgs(err), nil
		}
		if name == mcpserver.JobResultTool {
			return mediaShape(r, s.mediaResult(r, strings.TrimSpace(a.ID), mcpserver.JobResultTool)), nil
		}
		effort, err := effortArg(a.Effort)
		if err != nil {
			return mcpserver.ErrorResult(err), nil
		}
		return mediaShape(r, s.mediaRun(r, name, mcpserver.JobResultTool, func(r *http.Request) mediaDone {
			var said string
			var err error
			if name == mcpserver.VisionTool {
				said, err = s.visionMCPRun(r, strings.TrimSpace(a.Image), strings.TrimSpace(a.Prompt), strings.TrimSpace(a.Model), effort)
			} else {
				said, err = s.videoMCPRun(r, strings.TrimSpace(a.Video), strings.TrimSpace(a.Prompt), strings.TrimSpace(a.Model), effort)
			}
			if err != nil {
				return mediaDone{res: mcpserver.ErrorResult(err)}
			}
			return mediaDone{res: mcpserver.ToolResult(said, false)}
		})), nil
	}
	return nil, map[string]any{"code": -32601, "message": "method not found: " + m.Method}
}

// visionMCPRun has the image looked at as an image of a model's request
// would be, held to the calling gateway key's limit, and named in the
// Routing view as the agent's MCP call: by the model asked (one the key
// may use) else the one picked in Settings, at the effort asked else the
// one picked there. A full description with neither asked is the one
// kept for the image (describe); one asked of a model or an effort is
// its own.
func (s *Server) visionMCPRun(r *http.Request, image, prompt, asked, effort string) (string, error) {
	if image == "" {
		return "", mcpserver.Rejected("analyze_image needs an image: a file path, an http(s) URL or a data URL")
	}
	src, err := s.mcpImageSrc(r, image, mcpserver.VisionTool)
	if err != nil {
		return "", err
	}
	model, ok := seer()
	if asked != "" {
		if model, err = seerFor(r, mcpserver.VisionTool, asked, false); err != nil {
			return "", err
		}
		ok = true
	}
	if !ok {
		if provider.HeldSettings().Vision == "off" {
			return "", mcpserver.SearchError("Image recognition is off in magpie: pick a model for it in Extensions → MCP → Built-in tools → Image recognition")
		}
		return "", mcpserver.SearchError("magpie has no model that sees images: add a provider with one, or pick one in Extensions → MCP → Built-in tools → Image recognition")
	}
	release, err := reserveFor(access.Caller(r.Context()), int64(len(src)+len(prompt)), "", limitClock())
	if err != nil {
		return "", err
	}
	defer release()
	ctx := context.WithValue(r.Context(), describeForKey{}, describeFor{call: &CallFor{Agent: callerOf(r).agent, Missing: VisionMissing(), MCP: true}, effort: effort})
	var said string
	switch {
	case prompt == "" && asked == "" && effort == "":
		said, _, err = s.describe(ctx, model, src)
	case prompt == "":
		said, _, err = s.describeWith(ctx, model, src, visionSystem, "Describe this image.")
	default:
		said, _, err = s.describeWith(ctx, model, src, mcpserver.VisionAskSystem, prompt)
	}
	if err != nil {
		if r.Context().Err() == nil {
			log.Printf("vision MCP: %v", err)
		}
		return "", mcpserver.SearchError(fmt.Sprintf("magpie couldn't look at the image with %s: %v%s", model, err, missingSeerNote()))
	}
	return said, nil
}

// mcpImageSrc is an image an MCP tool (tool, which names it in what it says)
// was given, as the gateway's own APIs take it: a URL or data URL as it
// is, a file read into a data URL, a file sent to the router's upload URL
// (uploaded) too. A file is read only for an agent on
// this computer: another machine's path names none of its own here, and a
// shared magpie's files aren't its callers'. analyze_image and the image
// server's tools (image_mcp.go) read their images through it.
func (s *Server) mcpImageSrc(r *http.Request, image, tool string) (string, error) {
	low := strings.ToLower(image)
	switch {
	case strings.HasPrefix(low, "data:"):
		if !strings.HasPrefix(low, "data:image/") || !strings.Contains(low[:min(len(low), 64)], ";base64,") {
			return "", mcpserver.Rejected(tool + " takes a data URL of an image in base64 (data:image/png;base64,...)")
		}
		return image, nil
	case strings.HasPrefix(low, "http://"), strings.HasPrefix(low, "https://"):
		return image, nil
	}
	if b, _, _, ok, err := s.uploaded(r, image, tool, mcpserver.VisionFileMax); ok {
		if err != nil {
			return "", err
		}
		mime := http.DetectContentType(b)
		if !strings.HasPrefix(mime, "image/") {
			return "", mcpserver.Rejected(image + " isn't an image " + tool + " can read (PNG, JPEG, GIF or WebP): it reads as " + mime)
		}
		return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(b), nil
	}
	path := image
	if strings.HasPrefix(low, "file://") {
		path = image[len("file://"):]
	}
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, path[2:])
		}
	}
	if !filepath.IsAbs(path) {
		return "", mcpserver.Rejected(tool + " takes an absolute file path (the gateway doesn't know your agent's working folder), an http(s) URL or a data URL: " + image + " is none of them")
	}
	if !local(r) {
		return "", mcpserver.Rejected(tool + " reads a file by its path only for an agent on the computer magpie runs on: from another computer, send the file with " + mcpserver.UploadTool + " and give its magpie-upload: reference, or give the image as an http(s) URL or a data URL (data:image/png;base64,...)")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", mcpserver.Rejected(tool + " couldn't read " + path + ": " + err.Error())
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.IsDir() {
		return "", mcpserver.Rejected(path + " is a folder, not an image")
	} else if err == nil && st.Size() > mcpserver.VisionFileMax {
		return "", mcpserver.Rejected(fmt.Sprintf("%s is %d MB: %s reads images up to %d MB", path, st.Size()>>20, tool, mcpserver.VisionFileMax>>20))
	}
	b, err := io.ReadAll(io.LimitReader(f, mcpserver.VisionFileMax+1))
	if err != nil {
		return "", mcpserver.Rejected(tool + " couldn't read " + path + ": " + err.Error())
	}
	if len(b) > mcpserver.VisionFileMax {
		return "", mcpserver.Rejected(fmt.Sprintf("%s is over %d MB: %s reads images up to %d MB", path, mcpserver.VisionFileMax>>20, tool, mcpserver.VisionFileMax>>20))
	}
	mime := http.DetectContentType(b)
	if !strings.HasPrefix(mime, "image/") {
		return "", mcpserver.Rejected(path + " isn't an image " + tool + " can read (PNG, JPEG, GIF or WebP): it reads as " + mime)
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(b), nil
}
