package gateway

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/gateway/media/imagegen"
)

// magpie's image generation, the model Settings › Models › Images › Image generation
// names, is also an MCP server the gateway serves itself, beside image
// recognition's (JonahFu on X): Streamable HTTP at ImagePath, served and
// guarded as VisionPath is (serveMCP). The gateway can't write into the
// agent's project, so an image comes back in the answer, as MCP image
// content, and at a URL the gateway keeps it at for an hour
// (media_mcp.go); a video at the gateway's own /v1/videos/{id}/content.
// A drawing is a job (mediaRun), waited on with generation_result once it
// takes longer than mcpserver.JobWithin. What draws is the images API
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
				"When it is not ready within about " + strconv.Itoa(int(mcpserver.JobWithin/time.Second)) + " seconds, the answer is an id to wait on with " + mcpserver.GenerationResultTool + " instead. Write a detailed prompt: subject, style, composition, colours, any text to render exactly.",
			"inputSchema":  ro(mcpserver.ImageToolProps(mcpserver.ImageFrom), false),
			"outputSchema": mcpserver.MediaResultSchema,
			"annotations":  map[string]any{"readOnlyHint": false, "destructiveHint": false, "openWorldHint": true},
		},
		map[string]any{
			"name":  mcpserver.GenerateVideoTool,
			"title": "Generate video",
			"description": "Generate a short video from a text prompt, optionally starting from an image to animate, with a video model set up in Magpie (the one model names, else the default). It takes from ten seconds to a few minutes; " +
				"the answer is the URL to download the mp4 from (with the same Authorization header this server is called with), or, when it is not ready within about " + strconv.Itoa(int(mcpserver.JobWithin/time.Second)) + " seconds, an id to wait on with " + mcpserver.GenerationResultTool + ". " +
				"Nothing is saved in your project. Describe the subject, the motion and the camera: what moves, how, and what the shot is.",
			"inputSchema":  ro(mcpserver.VideoToolProps(mcpserver.ImageFrom), true),
			"outputSchema": mcpserver.MediaResultSchema,
			"annotations":  map[string]any{"readOnlyHint": false, "destructiveHint": false, "openWorldHint": true},
		},
		map[string]any{
			"name":  mcpserver.GenerationResultTool,
			"title": "Generation result",
			"description": "Wait for an image or video that " + mcpserver.GenerateImageTool + " or " + mcpserver.GenerateVideoTool + " said is still being made, by the id it gave, and get it. " +
				"It answers within about " + strconv.Itoa(int(mcpserver.JobWithin/time.Second)) + " seconds: if it is still not ready, call this again with the same id (don't generate it again).",
			"inputSchema":  map[string]any{"type": "object", "properties": mcpserver.ResultToolProps(), "required": []string{"id"}},
			"outputSchema": mcpserver.MediaResultSchema,
			"annotations":  map[string]any{"readOnlyHint": true, "openWorldHint": false},
		},
	}
}

func (s *Server) imageMCP(w http.ResponseWriter, r *http.Request) {
	s.serveMCP(w, r, "magpie's image generation", mcpserver.ImageServerName, mcpserver.VisionBody, builtinGated(s.imageMCPCall))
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
		return map[string]any{"tools": withUploads(r, imageMCPTools(r))}, nil
	case "tools/call":
		name, args, rpcErr := mcpserver.CallParams(m.Params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		if uploadsCall(r, name, imageMCPTools(r)) {
			return s.uploadMCPCall(r, args), nil
		}
		switch name {
		case mcpserver.GenerateImageTool:
			return mediaShape(r, s.imageMCPDraw(r, args)), nil
		case mcpserver.GenerateVideoTool:
			return mediaShape(r, s.imageMCPFilm(r, args)), nil
		case mcpserver.GenerationResultTool:
			var a struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(args, &a); err != nil {
				return mcpserver.BadArgs(err), nil
			}
			return mediaShape(r, s.mediaResult(r, strings.TrimSpace(a.ID), mcpserver.GenerationResultTool)), nil
		}
		return nil, map[string]any{"code": -32602, "message": "unknown tool " + name + ": this server has " + mcpserver.GenerateImageTool + ", " + mcpserver.GenerateVideoTool + " and " + mcpserver.GenerationResultTool}
	}
	return nil, map[string]any{"code": -32601, "message": "method not found: " + m.Method}
}

// imageMCPDraw starts generate_image's drawing and answers with what it
// made, or, while it is still drawing after mcpserver.JobWithin, with its id.
func (s *Server) imageMCPDraw(r *http.Request, raw json.RawMessage) map[string]any {
	j, refused := s.imageDraw(r, raw, imageMCPBase(r))
	if refused != nil {
		return refused
	}
	return s.mediaAwait(r, j, mcpserver.GenerationResultTool)
}

// imageDraw starts drawing what raw, generate_image's arguments, asks
// for, as r's caller: the job, whose result names each image at its URL
// under base, or the tool error it is refused with.
func (s *Server) imageDraw(r *http.Request, raw json.RawMessage, base string) (*mcpserver.MediaJob, map[string]any) {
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
	// the drawing goes on when the call has answered: a job of its own
	j, refused := s.mediaStart(r, mcpserver.GenerateImageTool, func(r *http.Request) mediaDone {
		defer release()
		rec := mcpserver.NewReplyRecorder()
		s.images(edit)(rec, mcpserver.InProcess(r, r.Context(), http.MethodPost, path, body))
		d := s.imageMCPDrawn(rec, who.KeyID, base, imagegen.AskedTier(tier, a.Size))
		// a drawing holds the reply, its copies and the images for a
		// moment: give the heap back to the system at once, as it is not
		// asked again
		debug.FreeOSMemory()
		return d
	})
	if refused != nil {
		release()
	}
	return j, refused
}

// imageMCPDrawn is the tool result of the images API's answer: each image
// at its URL, and in the answer itself (its file named in Inline, read
// again for each answer, mediaAnswer).
func (s *Server) imageMCPDrawn(rec *mcpserver.ReplyRecorder, key, base, tier string) mediaDone {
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
		return mediaDone{res: mcpserver.ToolResult("no image: "+mcpserver.ImageSaid(rec.Body.Bytes()), true)}
	}
	// the recorded reply is the images' base64 once more: the strings
	// parsed out of it are what is read from here
	rec.Body = bytes.Buffer{}
	if len(out.Data) == 0 {
		return mediaDone{res: mcpserver.ToolResult("no image came back", true)}
	}
	var inline, urls, lost, revised, pixels []string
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
		name, at := s.mediaKeep(img, mt, key, "image")
		urls = append(urls, base+mcpserver.FilesPath+at)
		in := len(img) <= mcpserver.FileInline
		if in {
			inline = append(inline, name)
		}
		files = append(files, mcpserver.MadeFile{URL: urls[len(urls)-1], Mime: mt, Inline: in})
		if d.Revised != "" {
			revised = append(revised, d.Revised)
		}
	}
	if len(urls) == 0 {
		return mediaDone{res: mcpserver.ToolResult(strings.Join(lost, "\n"), true)}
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
	if len(inline) < len(urls) {
		fmt.Fprintf(&b, "Images over %d MB are only at their URL.\n", mcpserver.FileInline>>20)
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
	res := map[string]any{"content": []any{map[string]any{"type": "text", "text": b.String()}}, "isError": false}
	return mediaDone{res: mcpserver.WithMeta(res, mcpserver.FilesMeta, files), inline: inline}
}

// imageMCPFilm starts generate_video's video and answers with where to
// download it, or, while it is still being made after mcpserver.JobWithin,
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
// mcpserver.JobWithin has passed.
func (s *Server) imageMCPVideo(r *http.Request, id string) map[string]any {
	deadline := time.Now().Add(mcpserver.JobWithin)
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
					"Don't ask for it again: in %d s, call %s with id %q to wait for it and get where to download it.\n", int(time.Since(started)/time.Second), mcpserver.ImageSaid(rec.Body.Bytes()), waitSeconds(next), mcpserver.ListedAs(r.Context(), mcpserver.GenerationResultTool), id), false), mcpserver.PendingMeta, id)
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
			return mcpserver.WithMeta(mcpserver.ToolResult(fmt.Sprintf("Generated a %svideo with %s. Download the mp4 from (with the same Authorization header as this server, from another computer):\n- %s\n", length, v.Model, at), false), mcpserver.FilesMeta, []mcpserver.MadeFile{{URL: at, Mime: "video/mp4"}})
		case "failed":
			msg := "it gave no reason"
			if v.Error != nil && v.Error.Message != "" {
				msg = v.Error.Message
			}
			return mcpserver.ToolResult("the video failed: "+msg, true)
		}
		if !time.Now().Add(imageMCPPoll).Before(deadline) {
			return mcpserver.WithMeta(mcpserver.ToolResult(fmt.Sprintf("The video is still being made (%s, %d s so far; it can take a few minutes). It goes on without this call. "+
				"Don't ask for it again: call %s with id %q to wait for it and get where to download it.\n", cmp.Or(v.Status, "queued"), int(time.Since(started)/time.Second), mcpserver.ListedAs(r.Context(), mcpserver.GenerationResultTool), id), false), mcpserver.PendingMeta, id)
		}
		select {
		case <-r.Context().Done():
			return mcpserver.ToolResult("the call ended before the video was made: call "+mcpserver.GenerationResultTool+" with id "+strconv.Quote(id), true)
		case <-time.After(imageMCPPoll):
		}
	}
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
