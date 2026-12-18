package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/textproto"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/gateway/media/imagegen"
	"github.com/yetone/magpie/internal/provider"
)

// drawImages asks an images API: generations, or edits with the images
// sent along.
// drawImages asks p's images API to draw: a vendor's own, in its shape,
// where magpie speaks it (imagegen.Vendors), else OpenAI's.
func (s *Server) drawImages(ctx context.Context, p provider.Provider, model string, d imagegen.Drawing) (imagegen.Drawn, int, error) {
	for _, v := range imagegen.Vendors {
		if v.Draws(p, model) {
			return v.Draw(ctx, s.media(), p, model, d)
		}
	}
	return s.drawOpenAIImages(ctx, p, model, d)
}

// drawOpenAIImages asks an images API of OpenAI's shape to draw: OpenAI's,
// a relay's, another magpie's, and a ChatGPT or Copilot account's, each
// with the fields it takes; an edit as JSON where only that is taken
// (ChatGPT's backend, SenseNova's U1), else as OpenAI's multipart form.
func (s *Server) drawOpenAIImages(ctx context.Context, p provider.Provider, model string, d imagegen.Drawing) (imagegen.Drawn, int, error) {
	base := imagegen.Base(p)
	var body []byte
	var ct, url string
	m := strings.ToLower(model)
	size := imagegen.APISize(p, model, d)
	// the body names the model as the vendor knows it (its wire name, or
	// the id a rename kept); what is chosen above and below reads the
	// model's own id
	sent := provider.UpstreamName(p, model)
	codex := imagegen.DrawsCodex(p)
	if codex {
		// sent the size and quality asked like any other, its backend
		// draws by the prompt all the same
		// (https://github.com/openai/codex/issues/28723), so the ratio is
		// said there too, and what it draws otherwise is fitted below
		// (codex_fit.go)
		d.Prompt = imagegen.CodexPrompt(d)
	}
	if len(d.Images) == 0 {
		req := map[string]any{"model": sent, "prompt": d.Prompt, "n": d.N}
		fields := map[string]string{"size": size, "quality": d.Quality, "background": d.Background, "output_format": d.Format}
		if imagegen.DrawsCopilot(p) {
			// Copilot CLI sends model, prompt, size and quality
			fields = map[string]string{"size": size, "quality": d.Quality}
		} else if !imagegen.DrawsCodex(p) {
			fields["complexity"] = d.Complexity
		}
		if p.IsRemoteMagpie() {
			// the other magpie sends it on in its vendor's own field
			fields["resolution"] = d.Tier
		}
		for k, v := range fields {
			if v != "" {
				req[k] = v
			}
		}
		// only dall-e gives a URL unless asked; gpt-image turns the field away
		if strings.Contains(m, "dall-e") || imagegen.SenseNovaDrawer(m) {
			req["response_format"] = imagesFormat(d.Want)
		}
		if imagegen.SenseNovaDrawer(m) {
			senseNovaFields(req, d)
		}
		body, _ = json.Marshal(req)
		ct, url = "application/json", base+"/images/generations"
	} else if imagegen.DrawsCodex(p) || imagegen.SenseNovaDrawer(m) {
		// ChatGPT's backend takes an edit only as JSON, each image a data URL;
		// so does SenseNova's for its U1 models, which answer in a URL unless
		// asked for base64
		req := map[string]any{"model": sent, "prompt": d.Prompt, "n": d.N}
		if imagegen.SenseNovaDrawer(m) {
			req["response_format"] = imagesFormat(d.Want)
			senseNovaFields(req, d)
		}
		for k, v := range map[string]string{"size": size, "quality": d.Quality, "background": d.Background, "output_format": d.Format} {
			if v != "" {
				req[k] = v
			}
		}
		var imgs []map[string]string
		for _, pic := range d.Images {
			imgs = append(imgs, map[string]string{"image_url": pic.DataURL()})
		}
		req["images"] = imgs
		if d.Mask != nil {
			req["mask"] = map[string]string{"image_url": d.Mask.DataURL()}
		}
		if d.Markup != nil {
			req["markup"] = map[string]string{"image_url": d.Markup.DataURL()}
		}
		body, _ = json.Marshal(req)
		ct, url = "application/json", base+"/images/edits"
	} else {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		for k, v := range map[string]string{"model": sent, "prompt": d.Prompt, "n": strconv.Itoa(d.N), "size": size, "quality": d.Quality, "complexity": d.Complexity, "background": d.Background, "output_format": d.Format} {
			if v != "" {
				mw.WriteField(k, v)
			}
		}
		if strings.Contains(m, "dall-e") {
			mw.WriteField("response_format", imagesFormat(d.Want))
		}
		if p.IsRemoteMagpie() && d.Tier != "" {
			mw.WriteField("resolution", d.Tier)
		}
		field := "image"
		if len(d.Images) > 1 {
			field = "image[]"
		}
		pics := append([]media.Picture(nil), d.Images...)
		fields := make([]string, len(pics))
		for i := range pics {
			fields[i] = field
		}
		if d.Mask != nil {
			pics, fields = append(pics, *d.Mask), append(fields, "mask")
		}
		if d.Markup != nil {
			pics, fields = append(pics, *d.Markup), append(fields, "markup")
		}
		for i, pic := range pics {
			if pic.URL != "" {
				b, mt, err := s.fetchPicture(ctx, pic.URL)
				if err != nil {
					return imagegen.Drawn{}, 400, err
				}
				pic = media.Picture{Mime: mt, Data: b}
			}
			h := textproto.MIMEHeader{}
			h.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename="image%d%s"`, fields[i], i, extOf(pic.Mime)))
			h.Set("Content-Type", pic.Mime)
			part, _ := mw.CreatePart(h)
			part.Write(pic.Data)
		}
		mw.Close()
		body, ct, url = buf.Bytes(), mw.FormDataContentType(), base+"/images/edits"
	}
	b, code, err := s.send(ctx, p, url, ct, body, true)
	if err != nil {
		return imagegen.Drawn{}, code, err
	}
	out, code, err := imagegen.ReadAnswer(s.media(), p, url, b, code)
	out.SentModel = sent
	if codex && err == nil {
		// the fallback: only an image drawn at another size or in another
		// format than asked is changed
		out = imagegen.CodexFit(d, out)
	}
	return out, code, err
}

// senseNovaOwn are the fields of SenseNova's images API that OpenAI's
// hasn't, which a caller can only send beside OpenAI's: watermark (a
// bool, false for none) and prompt_extend (a bool, true by default), as
// SenseTime's U1.5 Lite Token Plan page documents them (justforlxz on
// X: the watermark switch did nothing).
var senseNovaOwn = []string{"watermark", "prompt_extend"}

// senseNovaFields puts the caller's own SenseNova fields in req, as they
// came: a form's "false" as the bool SenseNova takes. One the caller
// didn't send is left to SenseNova's default.
func senseNovaFields(req map[string]any, d imagegen.Drawing) {
	for _, k := range senseNovaOwn {
		if v, ok := d.Extra[k]; ok {
			if d.Form {
				v = media.FormValue(k, v, nil)
			}
			req[k] = v
		}
	}
}

// imagesFormat is the response_format asked of an images API that answers
// in a link unless asked otherwise (dall-e, SenseNova's U1): url when the
// caller asked for url, which is then answered by that link, else
// b64_json.
func imagesFormat(want string) string {
	if strings.EqualFold(want, "url") {
		return "url"
	}
	return "b64_json"
}
