package catalog

import (
	"slices"
	"strings"
)

func imageInput(modalities []string) *bool {
	if modalities == nil {
		return nil
	}
	yes := slices.Contains(Kinds(modalities), "image")
	return &yes
}

// Kinds is a list's modalities as models.dev words them (text, image,
// audio, video, pdf), each once and in the order first met. A vendor may
// list the media types it takes instead: OpenCode Go's /models gives
// deepseek-v4.1-flash ["text","image/jpeg","image/png","image/gif",
// "image/webp"] and Gemini's application/pdf, which read word for word
// were no "image", so every model there that sees was taken for
// text-only (zeo9901 on Discord). An unknown word is kept as it is; nil
// stays nil, a list that said nothing.
func Kinds(modalities []string) []string {
	if modalities == nil {
		return nil
	}
	out := make([]string, 0, len(modalities))
	for _, m := range modalities {
		k := strings.ToLower(strings.TrimSpace(m))
		if typ, _, ok := strings.Cut(k, "/"); ok {
			switch {
			case typ == "image" || typ == "video" || typ == "audio" || typ == "text":
				k = typ
			case k == "application/pdf":
				k = "pdf"
			}
		}
		if k != "" && !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

// kindOrder is a list of kinds in one order, text, image, audio, video
// and pdf first, so two providers listing the same kinds apart vote alike.
func kindOrder(ks []string) []string {
	rank := func(k string) int {
		if i := slices.Index([]string{"text", "image", "audio", "video", "pdf"}, k); i >= 0 {
			return i
		}
		return 5
	}
	out := slices.Clone(ks)
	slices.SortStableFunc(out, func(a, b string) int {
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra - rb
		}
		return strings.Compare(a, b)
	})
	return out
}

func textModel(m mdModel) bool {
	if len(m.Modalities.Output) > 0 {
		text := false
		for _, o := range m.Modalities.Output {
			if o == "text" {
				text = true
			}
		}
		if !text {
			return false
		}
	}
	id := m.ID
	for _, bad := range []string{"embed", "-tts", "image", "audio", "-live", "robotics", "computer-use", "deep-research", "transcribe", "realtime", "moderation", "whisper", "dall-e", "sora"} {
		if strings.Contains(id, bad) {
			return false
		}
	}
	return true
}

// draws is whether a models.dev row is a model that makes images: one
// whose only output is images (gpt-image-1, imagen, flux), or that answers
// in text and images and is named for them (gemini-2.5-flash-image,
// gpt-5-image) — not a text model that can also put a chart in its answer
// (deep-research, openrouter/auto).
func draws(m mdModel) bool {
	if !slices.Contains(m.Modalities.Output, "image") {
		return false
	}
	id := strings.ToLower(m.ID)
	if strings.Contains(id, "deep-research") || strings.HasSuffix(id, "/auto") {
		return false
	}
	return !slices.Contains(m.Modalities.Output, "text") || DrawsID(id)
}

// DrawsID is whether a model's id names one that makes images, for a model
// the catalog doesn't know (one typed in, or a vendor's own list's). Banana
// is the Nano Banana the Gemini image models are called on a relay, whatever
// its spelling there (#2071). SenseNova's U1 models (sensenova-u1.5-lite,
// -fast) draw only, on its images API (lileo0668 on Discord).
func DrawsID(id string) bool {
	id = strings.ToLower(id)
	if FilmsID(id) || namesVideo(id) {
		return false
	}
	for _, w := range []string{"image", "imagen", "imagine", "dall-e", "flux", "seedream", "cogview", "stable-diffusion", "sdxl", "wanx", "kolors", "hidream", "banana", "sensenova-u1"} {
		if strings.Contains(id, w) {
			return true
		}
	}
	return false
}

// ImagesAPI is whether a model draws on an images API rather than answering
// in chat with pictures: gpt-image, dall-e, imagen, flux, seedream… — not
// gemini-*-image or gpt-5-image, which chat. iFlytek Loomy's Hy-Image
// generators (Hy-Image-3.5-preview) draw on its images API too (#4913).
// Z-Image draws on DashScope's native image API, not chat (#7834).
func ImagesAPI(id string) bool {
	id = strings.ToLower(id)
	if FilmsID(id) || namesVideo(id) {
		return false
	}
	if m := bareID(id); m == "z-image" || strings.HasPrefix(m, "z-image-") {
		return true
	}
	for _, w := range []string{"gpt-image", "chatgpt-image", "dall-e", "imagen", "imagine", "muse-image", "qwen-image", "wanx", "wan2", "seedream", "cogview", "flux", "stable-diffusion", "sdxl", "kolors", "hidream", "sensenova-u1", "hy-image", "h3-image", "glm-image"} {
		if strings.Contains(id, w) {
			return true
		}
	}
	return false
}

// FilmsID is whether a model's id names one that makes videos, for a model
// whose list says nothing of a kind: OpenAI's sora-2 and sora-2-pro are
// made at its OpenAI-shaped videos API, which the gateway speaks, but
// textModel counts their ids out of the chat models, and a list that
// marks no kind left them unlisted at all — never offered to talk to, and
// never marked a video model in the provider's editor (#4954). The other
// video families keep the faces their own APIs are asked on: Ark's
// Seedance at its tasks (gateway arkVideoModel), a MiniMax key's H3
// (video_minimax.go), and a model the user says makes videos (#1399).
func FilmsID(id string) bool {
	return strings.Contains(strings.ToLower(id), "sora")
}

// namesVideo is whether a model's id has the word video, t2v or i2v in
// it: no image model, whatever else the id says. grok-imagine-video says
// "imagine", which DrawsID and ImagesAPI read as an image model, so a Grok
// channel's video models were listed under its Image models, where nothing
// could mark them Video (iceloon on X); wanx2.1-t2v and wan2.5-i2v were
// read the same way. It makes no video model of them (#1399: a relay may
// not serve its videos API): they stay among the models to talk to, where
// the user marks them Video, unless the list says their kind
// (xaiFilms for xAI's own). A word, not a substring: cogvideox stays.
func namesVideo(id string) bool {
	n := len(id)
	for i := range n {
		if id[i] >= 0x80 {
			words := strings.FieldsFunc(strings.ToLower(id), func(r rune) bool { return (r < 'a' || r > 'z') && (r < '0' || r > '9') })
			return slices.ContainsFunc(words, func(w string) bool { return w == "video" || w == "t2v" || w == "i2v" })
		}
	}
	for i := 0; i < n; {
		for i < n {
			c := id[i]
			if ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') || ('0' <= c && c <= '9') {
				break
			}
			i++
		}
		start := i
		for i < n {
			c := id[i]
			if !(('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') || ('0' <= c && c <= '9')) {
				break
			}
			i++
		}
		switch i - start {
		case 3:
			if strings.EqualFold(id[start:i], "t2v") || strings.EqualFold(id[start:i], "i2v") {
				return true
			}
		case 5:
			if strings.EqualFold(id[start:i], "video") {
				return true
			}
		}
	}
	return false
}
