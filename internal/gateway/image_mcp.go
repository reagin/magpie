package gateway

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/gateway/media/imagegen"
	"github.com/yetone/magpie/internal/provider"
)

// magpie's image generation, the model Settings › Models › Images › Image generation
// names, is also an MCP server the gateway serves itself, beside image
// recognition's (JonahFu on X): Magpie Image (internal/imagemcp) is a stdio
// server the Library gives an agent on this computer, which a gateway in
// Docker, or an agent on another computer, has none of. Streamable HTTP at
// ImageMCPPath, served and guarded as VisionMCPPath is (serveMCP), with
// Magpie Image's tools and arguments (ImageToolProps, VideoToolProps)
// but where to save: the gateway can't write into the agent's project, so
// an image comes back in the answer, as MCP image content, and at a URL
// the gateway keeps it at for an hour (ImageMCPFiles); a video at the
// gateway's own /v1/videos/{id}/content. What draws is the images API
// itself (s.images, s.videosCreate), called in-process with the MCP
// request's caller, so a gateway key's models, limits and usage hold it
// as they hold /v1/images.

// imageMCPPoll is how often a call asks after its video: as often as
// WorkBuddy's own CLI does, and no more.
var imageMCPPoll = videoBusyFirst

// imageMCPTools are the server's tools as r's caller is given them: those
// a model can do now (ownToolOn), the models each generate tool may be
// asked for being those its key may use.
func imageMCPTools(r *http.Request) []any {
	tools := []any{}
	for _, t := range imageMCPToolsAll(r) {
		if ownToolOn(t.(map[string]any)["name"].(string)) {
			tools = append(tools, t)
		}
	}
	return tools
}

// imageMCPToolsAll are all the server's tools, whether a model can do
// them now or not.
func imageMCPToolsAll(r *http.Request) []any {
	ro := func(props map[string]any, video bool) map[string]any {
		_, shown, def := mediaModelsFor(r, video)
		props["model"] = mcpserver.MediaModelProp(video, shown, def)
		return map[string]any{"type": "object", "properties": props, "required": []string{"prompt"}}
	}
	return []any{
		map[string]any{
			"name":  mcpserver.GenerateImageTool,
			"title": "Generate image",
			"description": "Generate an image from a text prompt, or edit/combine images given as reference_images, with the image model set in Magpie (Extensions → MCP → Built-in tools → Image generation) or the one model names. " +
				"The image comes back in the answer and at a URL Magpie keeps it at for an hour (the link opens without a header, in a browser too, until it expires); nothing is saved in your project, so save it there yourself if you need it. " +
				"When it is not ready within about 20 seconds, the answer is an id to wait on with " + mcpserver.GenerationResultTool + " instead. Write a detailed prompt: subject, style, composition, colours, any text to render exactly.",
			"inputSchema": ro(mcpserver.ImageToolProps(mcpserver.ImageFrom), false),
			"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": false, "openWorldHint": true},
		},
		map[string]any{
			"name":  mcpserver.GenerateVideoTool,
			"title": "Generate video",
			"description": "Generate a short video from a text prompt, optionally starting from an image to animate, with a video model set up in Magpie (the one model names, else the default). It takes from ten seconds to a few minutes; " +
				"the answer is the URL to download the mp4 from (with the same Authorization header this server is called with), or, when it is not ready within about 20 seconds, an id to wait on with " + mcpserver.GenerationResultTool + ". " +
				"Nothing is saved in your project. Describe the subject, the motion and the camera: what moves, how, and what the shot is.",
			"inputSchema": ro(mcpserver.VideoToolProps(mcpserver.ImageFrom), true),
			"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": false, "openWorldHint": true},
		},
		map[string]any{
			"name":  mcpserver.GenerationResultTool,
			"title": "Generation result",
			"description": "Wait for an image or video that " + mcpserver.GenerateImageTool + " or " + mcpserver.GenerateVideoTool + " said is still being made, by the id it gave, and get it. " +
				"It answers within about " + strconv.Itoa(int(mcpserver.ImageWithin/time.Second)) + " seconds: if it is still not ready, call this again with the same id (don't generate it again).",
			"inputSchema": map[string]any{"type": "object", "properties": mcpserver.ResultToolProps(), "required": []string{"id"}},
			"annotations": map[string]any{"readOnlyHint": true, "openWorldHint": false},
		},
	}
}

func (s *Server) imageMCP(w http.ResponseWriter, r *http.Request) {
	serveMCP(w, r, "magpie's image generation", mcpserver.ImageServerName, mcpserver.VisionBody, builtinGated(s.imageMCPCall))
}

// imageMCPCall answers one request: its result, or its JSON-RPC error.
func (s *Server) imageMCPCall(r *http.Request, m mcpserver.Message) (any, map[string]any) {
	switch m.Method {
	case "initialize":
		return map[string]any{
			"protocolVersion": mcpserver.Version(m),
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "magpie-image", "title": "Magpie Image", "version": Version},
			"instructions":    mcpserver.GenerateImageTool + " draws with the image model set in magpie (Extensions → MCP → Built-in tools → Image generation) and " + mcpserver.GenerateVideoTool + " makes a short video; images come back in the answer and at a URL, videos at a URL, nothing is saved in your project.",
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": imageMCPTools(r)}, nil
	case mcpserver.MediaModelMethod:
		var p struct {
			Tool  string `json:"tool"`
			Model string `json:"model"`
		}
		json.Unmarshal(m.Params, &p)
		if p.Tool != mcpserver.GenerateImageTool && p.Tool != mcpserver.GenerateVideoTool {
			return nil, map[string]any{"code": -32602, "message": "no tool " + p.Tool + " takes a model"}
		}
		ref, err := mediaModelFor(r, p.Tool, p.Model)
		if err != nil {
			return nil, map[string]any{"code": -32602, "message": err.Error()}
		}
		return map[string]any{"model": ref}, nil
	case mcpserver.CalledMethod:
		return imageMCPCalled(r, m.Params)
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, map[string]any{"code": -32602, "message": "invalid params: " + err.Error()}
		}
		switch p.Name {
		case mcpserver.GenerateImageTool:
			return s.imageMCPDraw(r, p.Arguments), nil
		case mcpserver.GenerateVideoTool:
			return s.imageMCPFilm(r, p.Arguments), nil
		case mcpserver.GenerationResultTool:
			var a struct {
				ID string `json:"id"`
			}
			json.Unmarshal(p.Arguments, &a)
			return s.imageMCPResult(r, strings.TrimSpace(a.ID)), nil
		}
		return nil, map[string]any{"code": -32602, "message": "unknown tool " + p.Name + ": this server has " + mcpserver.GenerateImageTool + ", " + mcpserver.GenerateVideoTool + " and " + mcpserver.GenerationResultTool}
	}
	return nil, map[string]any{"code": -32601, "message": "method not found: " + m.Method}
}

// imageMCPDraw starts generate_image's drawing and answers with what it
// made, or, while it is still drawing after mcpserver.ImageWithin, with its id.
func (s *Server) imageMCPDraw(r *http.Request, raw json.RawMessage) map[string]any {
	j, refused := s.imageDraw(r, raw, imageMCPBase(r))
	if refused != nil {
		return refused
	}
	return s.imageMCPAwait(r, j)
}

// imageDraw starts drawing what raw, generate_image's arguments, asks
// for, as r's caller: the job, whose result names each image at its URL
// under base, or the tool error it is refused with. The chat page draws
// through it too (chatTurn.draw).
func (s *Server) imageDraw(r *http.Request, raw json.RawMessage, base string) (*mcpserver.ImageJob, map[string]any) {
	if off, ok := mcpserver.ImageGenOff(); ok {
		return nil, off
	}
	var a struct {
		Prompt     string   `json:"prompt"`
		Model      string   `json:"model"`
		Size       string   `json:"size"`
		N          int      `json:"n"`
		References []string `json:"reference_images"`
		Quality    string   `json:"quality"`
		Complexity string   `json:"complexity"`
		Background string   `json:"background"`
		Resolution string   `json:"resolution"`
		Format     string   `json:"output_format"`
		Mask       string   `json:"mask"`
		Seed       *int64   `json:"seed"`
		Negative   string   `json:"negative_prompt"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, mcpserver.Reject("invalid arguments: " + err.Error())
	}
	if strings.TrimSpace(a.Prompt) == "" {
		return nil, mcpserver.Reject(mcpserver.GenerateImageTool + " needs a prompt")
	}
	switch a.Format = strings.ToLower(strings.TrimSpace(a.Format)); a.Format {
	case "", "png", "jpeg", "webp":
	case "jpg":
		a.Format = "jpeg"
	default:
		return nil, mcpserver.Reject("output_format is png, jpeg or webp, not " + a.Format)
	}
	if a.Mask = strings.TrimSpace(a.Mask); a.Mask != "" && len(a.References) == 0 {
		return nil, mcpserver.Reject("a mask marks what to change in an image: give the image in reference_images")
	}
	tier, err := imagegen.Tier(a.Resolution, a.Size)
	if err != nil {
		return nil, mcpserver.Reject(err.Error())
	}
	req := map[string]any{"prompt": a.Prompt, "n": max(1, min(a.N, maxDrawings)), "response_format": "b64_json"}
	// a model named goes to the images API named, so a gateway key's
	// models hold it there (#882)
	if strings.TrimSpace(a.Model) != "" {
		ref, err := mediaModelFor(r, mcpserver.GenerateImageTool, a.Model)
		if err != nil {
			return nil, mcpserver.ErrorResult(err)
		}
		req["model"] = ref
	}
	for k, v := range map[string]string{"size": a.Size, "quality": a.Quality, "complexity": a.Complexity, "background": a.Background, "resolution": tier, "output_format": a.Format, "negative_prompt": strings.TrimSpace(a.Negative)} {
		if v != "" {
			req[k] = v
		}
	}
	// the images API sends a seed and a negative prompt on, among the
	// fields it doesn't read, to the vendors that take them (withExtra)
	if a.Seed != nil {
		req["seed"] = *a.Seed
	}
	edit := len(a.References) > 0
	size := len(a.Prompt)
	if edit {
		var images []map[string]string
		for _, ref := range a.References {
			src, err := s.mcpImageSrc(r, strings.TrimSpace(ref), mcpserver.GenerateImageTool)
			if err != nil {
				return nil, mcpserver.ErrorResult(err)
			}
			size += len(src)
			images = append(images, map[string]string{"image_url": src})
		}
		req["images"] = images
		if a.Mask != "" {
			src, err := s.mcpImageSrc(r, a.Mask, mcpserver.GenerateImageTool)
			if err != nil {
				return nil, mcpserver.ErrorResult(err)
			}
			size += len(src)
			req["mask"] = map[string]string{"image_url": src}
		}
	}
	who := access.Caller(r.Context())
	release, err := reserveFor(who, int64(size), "", limitClock())
	if err != nil {
		return nil, mcpserver.ErrorResult(err)
	}
	body, _ := json.Marshal(req)
	path := "/v1/images/generations"
	if edit {
		path = "/v1/images/edits"
	}
	// the drawing goes on when the call has answered: a job of its own,
	// with the call's caller (its key, its agent) but not its end
	in := mcpserver.InProcess(r, context.WithoutCancel(r.Context()), http.MethodPost, path, body)
	j := s.imageMCPStart(who.KeyID, mcpserver.UseOf(r.Context()), func() map[string]any {
		defer release()
		ctx, cancel := context.WithTimeout(in.Context(), mcpserver.ImageJobMost)
		defer cancel()
		rec := mcpserver.NewReplyRecorder()
		s.images(edit)(rec, in.WithContext(ctx))
		return s.imageMCPDrawn(rec, who.KeyID, base, imagegen.AskedTier(tier, a.Size))
	})
	return j, nil
}

// imageMCPDrawn is the tool result of the images API's answer: each image
// in it and at its URL.
func (s *Server) imageMCPDrawn(rec *mcpserver.ReplyRecorder, key, base, tier string) map[string]any {
	var out struct {
		Model string `json:"model"`
		Data  []struct {
			B64     string `json:"b64_json"`
			URL     string `json:"url"`
			Mime    string `json:"mime_type"`
			Revised string `json:"revised_prompt"`
		} `json:"data"`
		Text   string   `json:"text"`
		Fitted []string `json:"fitted_from"`
	}
	json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code() != http.StatusOK {
		return mcpserver.ToolResult("no image: "+mcpserver.ImageSaid(rec.Body.Bytes()), true)
	}
	// the recorded reply is the images' base64 once more: the strings
	// parsed out of it are what is read from here
	rec.Body = bytes.Buffer{}
	if len(out.Data) == 0 {
		return mcpserver.ToolResult("no image came back", true)
	}
	var content []any
	var urls, lost, revised, pixels []string
	var files []mcpserver.MadeFile
	for i, d := range out.Data {
		var img []byte
		mt := d.Mime
		var err error
		switch {
		case d.B64 != "":
			if img, err = base64.StdEncoding.DecodeString(d.B64); err != nil {
				lost = append(lost, fmt.Sprintf("image %d came back broken: %v", i+1, err))
				continue
			}
			out.Data[i].B64 = "" // each image's base64 goes as it is decoded
		case d.URL != "":
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			img, mt, err = FetchImage(ctx, PublicClient(), d.URL)
			cancel()
			if err != nil {
				lost = append(lost, fmt.Sprintf("image %d was drawn but couldn't be downloaded (%v); the vendor keeps it at %s for a while: download it from there", i+1, err, d.URL))
				continue
			}
		default:
			continue
		}
		// what the bytes are, over what the vendor says
		if sniffed := http.DetectContentType(img); strings.HasPrefix(sniffed, "image/") {
			mt = sniffed
		}
		if !strings.HasPrefix(mt, "image/") {
			mt = "image/png"
		}
		pixels = append(pixels, imagegen.PixelsOf(img))
		urls = append(urls, base+mcpserver.ImageFiles+s.imageMCPKeepFile(img, mt, key))
		inline := len(img) <= mcpserver.ImageInline
		if inline {
			content = append(content, map[string]any{"type": "image", "data": base64.StdEncoding.EncodeToString(img), "mimeType": mt})
		}
		files = append(files, mcpserver.MadeFile{URL: urls[len(urls)-1], Inline: inline})
		if d.Revised != "" {
			revised = append(revised, d.Revised)
		}
	}
	if len(urls) == 0 {
		return mcpserver.ToolResult(strings.Join(lost, "\n"), true)
	}
	var b strings.Builder
	what := "The image is"
	if len(urls) > 1 {
		what = "The images are"
	}
	fmt.Fprintf(&b, "Generated with %s. %s in this answer and can be downloaded for an hour from (the link opens without a header, in a browser too, until it expires; whoever has it can open the image):\n", out.Model, what)
	for _, u := range urls {
		fmt.Fprintf(&b, "- %s\n", u)
	}
	b.WriteString(imagegen.PixelsSaid(pixels, tier))
	if len(out.Fitted) > 0 {
		fmt.Fprintf(&b, "The model's backend didn't draw at the size asked (https://github.com/openai/codex/issues/28723) but at %s; magpie cropped it about its centre and scaled it to the size asked, so an image scaled up has the size but not the detail of one drawn at it.\n", strings.Join(out.Fitted, ", "))
	}
	if len(content) < len(urls) {
		fmt.Fprintf(&b, "Images over %d MB are only at their URL.\n", mcpserver.ImageInline>>20)
	}
	for _, l := range lost {
		fmt.Fprintf(&b, "Not saved: %s\n", l)
	}
	if len(revised) > 0 {
		fmt.Fprintf(&b, "The model drew from this prompt: %s\n", revised[0])
	}
	if t := strings.TrimSpace(out.Text); t != "" {
		fmt.Fprintf(&b, "The model said: %s\n", t)
	}
	content = append([]any{map[string]any{"type": "text", "text": b.String()}}, content...)
	return mcpserver.WithMeta(map[string]any{"content": content, "isError": false}, mcpserver.FilesMeta, files)
}

// imageMCPFilm starts generate_video's video and answers with where to
// download it, or, while it is still being made after mcpserver.ImageWithin,
// with its id.
func (s *Server) imageMCPFilm(r *http.Request, raw json.RawMessage) map[string]any {
	if off, ok := mcpserver.VideoGenOff(); ok {
		return off
	}
	var a struct {
		Prompt     string   `json:"prompt"`
		Model      string   `json:"model"`
		Seconds    any      `json:"seconds"`
		Size       string   `json:"size"`
		Image      string   `json:"image"`
		References []string `json:"reference_images"`
		Last       string   `json:"last_frame"`
		Negative   string   `json:"negative_prompt"`
		Seed       *int64   `json:"seed"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return mcpserver.Reject("invalid arguments: " + err.Error())
	}
	if strings.TrimSpace(a.Prompt) == "" {
		return mcpserver.Reject(mcpserver.GenerateVideoTool + " needs a prompt")
	}
	if a.Last = strings.TrimSpace(a.Last); a.Last != "" && strings.TrimSpace(a.Image) == "" {
		return mcpserver.Reject("last_frame is where the video ends: give the frame it starts from in image")
	}
	req := map[string]any{"prompt": a.Prompt}
	// the videos API sends a seed and a negative prompt on, among the
	// fields it doesn't read, to the vendors that take them
	if n := strings.TrimSpace(a.Negative); n != "" {
		req["negative_prompt"] = n
	}
	if a.Seed != nil {
		req["seed"] = *a.Seed
	}
	if strings.TrimSpace(a.Model) != "" {
		ref, err := mediaModelFor(r, mcpserver.GenerateVideoTool, a.Model)
		if err != nil {
			return mcpserver.ErrorResult(err)
		}
		req["model"] = ref
	}
	switch v := a.Seconds.(type) {
	case nil:
	case float64:
		if v != float64(int(v)) || v < 1 || v > 15 {
			return mcpserver.Reject("seconds is a whole number from 1 to 15")
		}
		req["seconds"] = strconv.Itoa(int(v))
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n < 1 || n > 15 {
			return mcpserver.Reject("seconds is a whole number from 1 to 15")
		}
		req["seconds"] = strconv.Itoa(n)
	default:
		return mcpserver.Reject("seconds is a whole number from 1 to 15")
	}
	if a.Size != "" {
		req["size"] = a.Size
	}
	size := len(a.Prompt)
	if a.Image != "" {
		src, err := s.mcpImageSrc(r, strings.TrimSpace(a.Image), mcpserver.GenerateVideoTool)
		if err != nil {
			return mcpserver.ErrorResult(err)
		}
		size += len(src)
		req["input_reference"] = map[string]string{"image_url": src}
	}
	if a.Last != "" {
		src, err := s.mcpImageSrc(r, a.Last, mcpserver.GenerateVideoTool)
		if err != nil {
			return mcpserver.ErrorResult(err)
		}
		size += len(src)
		req["last_frame"] = map[string]string{"image_url": src}
	}
	if len(a.References) > 0 {
		var refs []map[string]string
		for _, ref := range a.References {
			src, err := s.mcpImageSrc(r, strings.TrimSpace(ref), mcpserver.GenerateVideoTool)
			if err != nil {
				return mcpserver.ErrorResult(err)
			}
			size += len(src)
			refs = append(refs, map[string]string{"image_url": src})
		}
		req["reference_images"] = refs
	}
	release, err := reserveFor(access.Caller(r.Context()), int64(size), "", limitClock())
	if err != nil {
		return mcpserver.ErrorResult(err)
	}
	body, _ := json.Marshal(req)
	rec := mcpserver.NewReplyRecorder()
	s.videosCreate(rec, mcpserver.InProcess(r, r.Context(), http.MethodPost, "/v1/videos", body))
	release()
	if rec.Code() != http.StatusOK {
		return mcpserver.ToolResult("no video: "+mcpserver.ImageSaid(rec.Body.Bytes()), true)
	}
	var v struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(rec.Body.Bytes(), &v) != nil || v.ID == "" {
		return mcpserver.ToolResult("no video: the answer has no id: "+mcpserver.ImageSaid(rec.Body.Bytes()), true)
	}
	return s.imageMCPVideo(r, v.ID)
}

// imageMCPVideo asks after video id until it is made, fails, or
// mcpserver.ImageWithin has passed.
func (s *Server) imageMCPVideo(r *http.Request, id string) map[string]any {
	deadline := time.Now().Add(mcpserver.ImageWithin)
	started := time.Now()
	for {
		in := mcpserver.InProcess(r, r.Context(), http.MethodGet, "/v1/videos/"+id, nil)
		in.SetPathValue("id", id)
		rec := mcpserver.NewReplyRecorder()
		s.videosGet(rec, in)
		next := imageMCPPoll
		if rec.Code() == http.StatusTooManyRequests {
			// the vendor asked to wait (WorkBuddy's 429): the video goes on
			next = max(next, retryAfter(rec.Header(), time.Now()))
			if !time.Now().Add(next).Before(deadline) {
				return mcpserver.WithMeta(mcpserver.ToolResult(fmt.Sprintf("The video is still being made (%d s so far), but its vendor asked to wait before it is asked after again (%s). It goes on without this call. "+
					"Don't ask for it again: in %d s, call %s with id %q to wait for it and get where to download it.\n", int(time.Since(started)/time.Second), mcpserver.ImageSaid(rec.Body.Bytes()), waitSeconds(next), mcpserver.GenerationResultTool, id), false), mcpserver.PendingMeta, id)
			}
			select {
			case <-r.Context().Done():
				return mcpserver.ToolResult("the call ended before the video was made: call "+mcpserver.GenerationResultTool+" with id "+strconv.Quote(id), true)
			case <-time.After(next):
			}
			continue
		}
		if rec.Code() != http.StatusOK {
			return mcpserver.ToolResult(fmt.Sprintf("asking after the video (%s): %s", id, mcpserver.ImageSaid(rec.Body.Bytes())), true)
		}
		var v struct {
			Status  string `json:"status"`
			Model   string `json:"model"`
			Seconds string `json:"seconds"`
			Error   *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		json.Unmarshal(rec.Body.Bytes(), &v)
		// the video's model, provider/model, for a call that only asks after it
		mcpserver.UseOf(r.Context()).UsedRef(v.Model)
		switch v.Status {
		case "completed":
			length := ""
			if v.Seconds != "" {
				length = v.Seconds + "-second "
			}
			at := imageMCPBase(r) + "/v1/videos/" + id + "/content"
			return mcpserver.WithMeta(mcpserver.ToolResult(fmt.Sprintf("Generated a %svideo with %s. Download the mp4 from (with the same Authorization header as this server, from another computer):\n- %s\n", length, v.Model, at), false), mcpserver.FilesMeta, []mcpserver.MadeFile{{URL: at}})
		case "failed":
			msg := "it gave no reason"
			if v.Error != nil && v.Error.Message != "" {
				msg = v.Error.Message
			}
			return mcpserver.ToolResult("the video failed: "+msg, true)
		}
		if !time.Now().Add(imageMCPPoll).Before(deadline) {
			return mcpserver.WithMeta(mcpserver.ToolResult(fmt.Sprintf("The video is still being made (%s, %d s so far; it can take a few minutes). It goes on without this call. "+
				"Don't ask for it again: call %s with id %q to wait for it and get where to download it.\n", cmp.Or(v.Status, "queued"), int(time.Since(started)/time.Second), mcpserver.GenerationResultTool, id), false), mcpserver.PendingMeta, id)
		}
		select {
		case <-r.Context().Done():
			return mcpserver.ToolResult("the call ended before the video was made: call "+mcpserver.GenerationResultTool+" with id "+strconv.Quote(id), true)
		case <-time.After(imageMCPPoll):
		}
	}
}

// imageMCPResult is generation_result's answer for id: a video's, by its
// own id, or a drawing's, started by the same key.
func (s *Server) imageMCPResult(r *http.Request, id string) map[string]any {
	if id == "" {
		return mcpserver.Reject(mcpserver.GenerationResultTool + " needs the id " + mcpserver.GenerateImageTool + " or " + mcpserver.GenerateVideoTool + " answered with")
	}
	if strings.HasPrefix(id, "video_") {
		return s.imageMCPVideo(r, id)
	}
	st := &s.imageStore
	st.Mu.Lock()
	j := st.Jobs[id]
	st.Mu.Unlock()
	if j == nil || j.Key != access.Caller(r.Context()).KeyID {
		return mcpserver.Reject(fmt.Sprintf("no image is being made as %q (magpie may have been restarted, or it was made over an hour ago): generate it again", id))
	}
	return s.imageMCPAwait(r, j)
}

// imageMCPStart runs draw as a job started by key, in a call that is use.
func (s *Server) imageMCPStart(key string, use *mcpserver.Use, draw func() map[string]any) *mcpserver.ImageJob {
	st := &s.imageStore
	j := &mcpserver.ImageJob{ID: "img_" + mcpserver.RandomHex(12), Key: key, Started: time.Now(), Done: make(chan struct{}), Use: use}
	st.Mu.Lock()
	if st.Jobs == nil {
		st.Jobs = map[string]*mcpserver.ImageJob{}
	}
	for id, old := range st.Jobs {
		select {
		case <-old.Done:
			if time.Since(old.Started) > mcpserver.ImageKeep {
				delete(st.Jobs, id)
			}
		default:
		}
	}
	st.Jobs[j.ID] = j
	st.Running.Add(1)
	st.Mu.Unlock()
	go func() {
		defer st.Running.Done()
		defer close(j.Done)
		j.Result = draw()
		// a drawing holds the reply, its copies and the images for a moment:
		// give the heap back to the system at once, as it is not asked again
		debug.FreeOSMemory()
	}()
	return j
}

// imageMCPAwait waits up to mcpserver.ImageWithin for j.
func (s *Server) imageMCPAwait(r *http.Request, j *mcpserver.ImageJob) map[string]any {
	limit := time.NewTimer(mcpserver.ImageWithin)
	defer limit.Stop()
	select {
	case <-j.Done:
		mcpserver.UseOf(r.Context()).From(j.Use)
		return j.Result
	case <-limit.C:
	case <-r.Context().Done():
	}
	return mcpserver.WithMeta(mcpserver.ToolResult(fmt.Sprintf("The image is still being made (%d s so far; it can take a few minutes). It goes on without this call. "+
		"Don't ask for it again: call %s with id %q to wait for it and get it.\n", int(time.Since(j.Started)/time.Second), mcpserver.GenerationResultTool, j.ID), false), mcpserver.PendingMeta, j.ID)
}

// imageMCPKeepFile keeps img for an hour, for key, and is its file's name
// with the token that opens it (?t=, mcpserver.ImageFileToken).
func (s *Server) imageMCPKeepFile(img []byte, mt, key string) string {
	st := &s.imageStore
	name := mcpserver.RandomHex(16) + extOf(mt)
	made := time.Now()
	st.Mu.Lock()
	defer st.Mu.Unlock()
	if st.Files == nil {
		st.Files = map[string]*mcpserver.ImageFile{}
	}
	if st.Secret == nil {
		st.Secret = make([]byte, 32)
		rand.Read(st.Secret)
	}
	// on disk: images held for an hour in memory were up to 256 MB of the
	// process's, for as long as no new image pushed them out
	dir := mcpserver.ImageFilesDir()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(dir, 0o700); err != nil || os.WriteFile(path, img, 0o600) != nil {
		path = ""
	}
	f := &mcpserver.ImageFile{Path: path, Size: len(img), Mime: mt, Key: key, Made: made}
	if path == "" {
		f.Mem = img
	}
	st.Files[name] = f
	at := name + "?" + mcpserver.ImageTokenParam + "=" + mcpserver.ImageFileToken(st.Secret, name, key, made.Add(mcpserver.ImageKeep).Unix())
	st.Order = append(st.Order, name)
	st.Bytes += len(img)
	for len(st.Order) > 1 && (st.Bytes > mcpserver.ImageFilesMost || time.Since(st.Files[st.Order[0]].Made) > mcpserver.ImageKeep) {
		old := st.Order[0]
		st.Order = st.Order[1:]
		st.Drop(old)
	}
	// and gone at its hour even when no image follows it
	time.AfterFunc(mcpserver.ImageKeep+time.Minute, func() {
		st.Mu.Lock()
		defer st.Mu.Unlock()
		if f := st.Files[name]; f != nil {
			st.Order = slices.DeleteFunc(st.Order, func(n string) bool { return n == name })
			st.Drop(name)
		}
	})
	return at
}

// imageTokenAsked: r is a GET or HEAD of one of the image server's files
// with a token and no key, which lanGuard lets through to imageMCPFile
// for it to judge the token; anything else is judged as every request is.
func imageTokenAsked(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead || r.URL.RawPath != "" {
		return false
	}
	name, ok := strings.CutPrefix(r.URL.Path, mcpserver.ImageFiles)
	return ok && name != "" && !strings.Contains(name, "/") && r.URL.Query().Get(mcpserver.ImageTokenParam) != "" && len(callerKeys(r)) == 0
}

// imageMCPFile serves an image the server made: to the key that had it
// made, guarded as the server is, or to whoever has the URL it was handed
// out at, with its token, within the hour. The token is the only thing
// that lets a request without that key in: the allow list, sharing and a
// web page's Origin are judged as for every request.
func (s *Server) imageMCPFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "GET an image here", http.StatusMethodNotAllowed)
		return
	}
	name := r.PathValue("name")
	st := &s.imageStore
	st.Mu.Lock()
	f := st.Files[name]
	if f != nil && time.Since(f.Made) > mcpserver.ImageKeep {
		f = nil
	}
	tokened := f != nil && st.TokenOpens(r, name, f)
	st.Mu.Unlock()
	// the key that had it made is still on: revoking a key takes its
	// links with it (read outside the store's lock: it reads a file)
	tokened = tokened && (f.Key == "" || access.On(f.Key))
	if !local(r) && !sharedWith(r) && !(tokened && remoteKeyed()) {
		if remoteKeyed() && len(callerKeys(r)) == 0 {
			// lanGuard let a token through that opens nothing: refused
			// as a request without a key is
			writeError(w, provider.Chat, http.StatusUnauthorized, refusedKey(""))
			return
		}
		http.Error(w, "magpie's images are served to another machine only when magpie is shared on the local network and the request carries a gateway key (Authorization: Bearer <key>) or the link's own token", http.StatusForbidden)
		return
	}
	if o := r.Header.Get("Origin"); o != "" && !corsAllowed(o) {
		http.Error(w, "magpie's images are served to agents, not web pages", http.StatusForbidden)
		return
	}
	// another key's image is as good as none: its name says nothing
	if f == nil || !tokened && f.Key != access.Caller(r.Context()).KeyID {
		http.Error(w, "no such image: images are kept for an hour, and only for the key that had them made or the link they were handed out at", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", f.Mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	if strings.HasPrefix(f.Mime, "image/svg") {
		// a vendor's SVG opened on its own runs nothing: script in it
		// would be on the gateway's own origin, which a local page may
		// ask without a key (as the GUI's SVG icons are served)
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	}
	// ranges, which a player asks a video in (Safari only plays an MP4
	// served so)
	if f.Path == "" {
		http.ServeContent(w, r, "", f.Made, bytes.NewReader(f.Mem))
		return
	}
	file, err := os.Open(f.Path)
	if err != nil {
		http.Error(w, "no such image", http.StatusNotFound)
		return
	}
	defer file.Close()
	http.ServeContent(w, r, "", f.Made, file)
}

// imageMCPBase is the address the agent reaches the gateway at, for the
// URLs it is given.
func imageMCPBase(r *http.Request) string {
	if u := publicURL(); u != "" {
		return u
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}
