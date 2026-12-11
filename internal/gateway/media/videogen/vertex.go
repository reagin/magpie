package videogen

// Vertex AI makes videos with Veo at a project (docs.cloud.google.com
// veo-video-generation and the Veo 3.1 model page, read 12-11), signed as
// its chat is:
//
//	POST <base>/publishers/google/models/<model>:predictLongRunning
//	{"instances": [{"prompt", "image": {"bytesBase64Encoded", "mimeType"},
//	  "lastFrame": {…}, "referenceImages": [{"image": {…}, "referenceType":
//	  "asset"}]}],
//	 "parameters": {"sampleCount": 1, "durationSeconds": 4|6|8,
//	  "aspectRatio": "16:9"|"9:16", "resolution": "720p"|"1080p",
//	  "generateAudio", "negativePrompt", "seed"…}}
//
// answers with its operation's name; POST
// <base>/publishers/google/models/<model>:fetchPredictOperation
// {"operationName"} says whether it is done, and once it is,
// response.videos[0]: the MP4's bytes in base64, passed on from there.
// A storageUri, which would have it written to a bucket instead, isn't
// taken: the provider's token is sent to its project's address alone.
// Express mode's key makes none.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/provider"
)

// filmsVertex is whether p, a Vertex AI provider, makes Veo's videos: at a
// project, which express mode's key has none of.
func filmsVertex(p provider.Provider) bool {
	return p.IsVertex() && !p.VertexExpress() && p.Base(provider.Gemini) != ""
}

// vertexModelAt is where on p model's long-running requests go.
func vertexModelAt(p provider.Provider, model string) string {
	return p.Base(provider.Gemini) + "/publishers/google/models/" + url.PathEscape(model)
}

// vertexOperationModel is the model an operation's name says it runs on:
// …/publishers/google/models/<model>/operations/<id>.
func vertexOperationModel(op string) string {
	_, rest, ok := strings.Cut(op, "/models/")
	if !ok {
		return ""
	}
	model, _, _ := strings.Cut(rest, "/")
	return model
}

// vertexImage is pic as Vertex AI takes an image: its bytes in base64, a
// gs:// object as itself.
func vertexImage(ctx context.Context, tr media.Transport, pic media.Picture) (map[string]string, error) {
	if strings.HasPrefix(pic.URL, "gs://") {
		return map[string]string{"gcsUri": pic.URL, "mimeType": "image/png"}, nil
	}
	data, mime := pic.Data, pic.Mime
	if pic.URL != "" {
		var err error
		if data, mime, err = tr.FetchPicture(ctx, pic.URL); err != nil {
			return nil, err
		}
	}
	return map[string]string{"bytesBase64Encoded": base64.StdEncoding.EncodeToString(data), "mimeType": mime}, nil
}

// vertexVideoBody is f as Veo takes it: one video, the images in the
// instance, the length in whole seconds, the ratio and resolution from
// size, and the caller's other fields as parameters.
func vertexVideoBody(ctx context.Context, tr media.Transport, f Filming) ([]byte, error) {
	if (f.Start != nil || f.End != nil) && len(f.References) > 0 {
		return nil, errors.New("Veo makes a video from a first or last frame, or from reference images, not both: send one or the other")
	}
	if f.End != nil && f.Start == nil {
		return nil, errors.New("Veo makes a video to a last frame from a first one: send both")
	}
	if len(f.References) > 3 {
		return nil, fmt.Errorf("Veo takes at most 3 reference images, not %d", len(f.References))
	}
	inst := map[string]any{"prompt": f.Prompt}
	var err error
	if f.Start != nil {
		if inst["image"], err = vertexImage(ctx, tr, *f.Start); err != nil {
			return nil, err
		}
	}
	if f.End != nil {
		if inst["lastFrame"], err = vertexImage(ctx, tr, *f.End); err != nil {
			return nil, err
		}
	}
	var refs []map[string]any
	for _, pic := range f.References {
		img, err := vertexImage(ctx, tr, pic)
		if err != nil {
			return nil, err
		}
		refs = append(refs, map[string]any{"image": img, "referenceType": "asset"})
	}
	if len(refs) > 0 {
		inst["referenceImages"] = refs
	}
	if _, ok := f.Extra["storageUri"]; ok {
		return nil, errors.New("storageUri isn't taken: magpie passes Veo's video on itself, which a video written to a bucket it can't fetch would keep from you")
	}
	params := map[string]any{"sampleCount": 1}
	if f.Seconds != "" {
		n, err := strconv.Atoi(strings.TrimSpace(f.Seconds))
		if err != nil {
			return nil, fmt.Errorf("seconds %q isn't a whole number of seconds, as Veo takes", f.Seconds)
		}
		params["durationSeconds"] = n
	}
	size := strings.TrimSpace(f.Size)
	if a, b, ok := strings.Cut(size, ":"); ok {
		size = a + "x" + b
	}
	if r := media.AspectAmong(size, []string{"16:9", "9:16"}); r != "" {
		params["aspectRatio"] = r
	}
	if r := pixelResolution(f.Size); r == "1080p" || r == "720p" {
		params["resolution"] = r
	}
	for k, v := range f.Extra {
		if f.Form {
			v = media.FormValue(k, v, []string{"negativePrompt", "personGeneration", "resolution", "aspectRatio", "compressionQuality", "resizeMode"})
		}
		params[k] = v
	}
	return json.Marshal(map[string]any{"instances": []any{inst}, "parameters": params})
}

// vertexOperation is a Veo operation as fetchPredictOperation answers it.
func vertexOperation(b []byte) (State, error) {
	var op struct {
		Done     bool `json:"done"`
		Response struct {
			RaiMediaFilteredCount   int      `json:"raiMediaFilteredCount"`
			RaiMediaFilteredReasons []string `json:"raiMediaFilteredReasons"`
			Videos                  []struct {
				BytesBase64Encoded string `json:"bytesBase64Encoded"`
				GcsURI             string `json:"gcsUri"`
				MimeType           string `json:"mimeType"`
			} `json:"videos"`
		} `json:"response"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	var st State
	if err := json.Unmarshal(b, &op); err != nil {
		return st, err
	}
	switch {
	case op.Error != nil:
		st.Status, st.Error.Code, st.Error.Message = "failed", strconv.Itoa(op.Error.Code), "Vertex AI: "+op.Error.Message
	case !op.Done:
		st.Status = "running"
	case len(op.Response.Videos) == 0:
		st.Status, st.Error.Message = "failed", "Vertex AI made no video"
		if op.Response.RaiMediaFilteredCount > 0 {
			st.Error.Message = "Vertex AI held the video back as unsafe: " + strings.Join(op.Response.RaiMediaFilteredReasons, "; ")
		}
	default:
		v := op.Response.Videos[0]
		if v.BytesBase64Encoded == "" {
			st.Status, st.Error.Message = "failed", "Vertex AI wrote the video to "+v.GcsURI+", which magpie can't fetch"
			break
		}
		data, err := base64.StdEncoding.DecodeString(v.BytesBase64Encoded)
		if err != nil {
			return st, fmt.Errorf("the video's bytes aren't base64: %v", err)
		}
		st.Status, st.Mime, st.Data = "succeeded", v.MimeType, data
	}
	return st, nil
}

// vertexVideos is Vertex AI's Veo, at the provider's project, the video
// asked after by its operation's name
var vertexVideos = API{
	Name:   "Vertex AI",
	Makes:  planVideomaker,
	Models: PlanModels,
	ids:    idBase64,
	Start: func(ctx context.Context, tr media.Transport, p provider.Provider, model string, f Filming) (Request, error) {
		body, err := vertexVideoBody(ctx, tr, f)
		return Request{At: vertexModelAt(p, model) + ":predictLongRunning", Body: body, Field: "name"}, err
	},
	Status: func(ctx context.Context, tr media.Transport, p provider.Provider, op string) (State, int, error) {
		model := vertexOperationModel(op)
		if model == "" {
			return State{}, 404, fmt.Errorf("%q isn't a Veo operation", op)
		}
		body, _ := json.Marshal(map[string]string{"operationName": op})
		b, code, err := tr.Send(ctx, p, http.MethodPost, vertexModelAt(p, model)+":fetchPredictOperation", "application/json", body, true, nil)
		if err != nil {
			return State{}, code, err
		}
		st, err := vertexOperation(b)
		if err != nil {
			return st, 502, fmt.Errorf("%s's answer isn't an operation's: %v", p.Name, err)
		}
		st.Model = model
		return st, 200, nil
	},
}
