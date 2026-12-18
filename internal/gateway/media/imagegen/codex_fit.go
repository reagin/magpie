package imagegen

// A ChatGPT account's images backend (DrawsCodex) is sent the size,
// quality and output_format asked, as OpenAI's images API takes them
// (drawOpenAIImages), and an image it draws as asked is passed on as it
// came. What follows is the fallback for when it doesn't: the backend now
// draws at a size of its own choosing (1024x1024, 1536x1024, 1024x1536
// and near them), as PNG, whatever size, 2K or 4K was asked, and its
// quality isn't told by the image at all. Upstream issue, still open:
// https://github.com/openai/codex/issues/28723
//
// So the shape asked is also said in the prompt, whose words its size
// follows, and an image that comes back at another size or in another
// format is fitted here to what was asked: cropped about its centre to
// the ratio, scaled to the size, and written in the format. Scaled up to
// 2K or 4K from the ~1.5K drawn it has the size asked but no more detail;
// the reply says it was fitted (Drawn.FittedFrom). Once the backend draws
// at the size asked, nothing here changes an image.

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	_ "image/gif" // read, as a vendor may answer in it
	"image/jpeg"
	"image/png"
	"strconv"
	"strings"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // read, as a vendor may answer in it

	"github.com/yetone/magpie/internal/gateway/media"
)

// CodexPrompt is d's prompt with the ratio asked said in it, for a ChatGPT
// account's backend, which sizes the image by the prompt and not by the
// size sent beside it (https://github.com/openai/codex/issues/28723).
func CodexPrompt(d Drawing) string {
	r := AspectOf(d.Shape())
	if r == "" {
		return d.Prompt
	}
	a, b := ratioParts(r)
	shape := "square"
	if a > b {
		shape = "landscape"
	} else if b > a {
		shape = "portrait"
	}
	return d.Prompt + "\n\nCompose it as a " + shape + " image with an aspect ratio of " + r + "."
}

// CodexFit is the fallback for an image a ChatGPT account drew at another
// size or in another format than asked
// (https://github.com/openai/codex/issues/28723): each such image of out
// fitted to d, the size it names (WIDTHxHEIGHT), its tier at its ratio
// (or at the drawn one), or its ratio alone; and its format. One drawn as
// asked is kept as it came. out.FittedFrom says the size each one changed
// came back at.
func CodexFit(d Drawing, out Drawn) Drawn {
	for i, pic := range out.Images {
		if len(pic.Data) == 0 {
			continue
		}
		fitted, from, ok := codexFitOne(d, pic)
		if !ok {
			continue
		}
		out.Images[i] = fitted
		if from != "" {
			out.FittedFrom = append(out.FittedFrom, from)
		}
	}
	return out
}

// codexFitOne is pic fitted to d, and the size it was drawn at when that
// changed; false when nothing needed changing, or it can't be read.
func codexFitOne(d Drawing, pic media.Picture) (media.Picture, string, bool) {
	src, kind, err := image.Decode(bytes.NewReader(pic.Data))
	if err != nil {
		return pic, "", false
	}
	b := src.Bounds()
	w0, h0 := b.Dx(), b.Dy()
	tw, th := codexTarget(d, w0, h0)
	resized := tw > 0 && th > 0 && (tw != w0 || th != h0)
	format := codexFormat(d.Format, kind)
	if !resized && format == kind {
		return pic, "", false
	}
	img := src
	if resized {
		crop := centreCrop(b, tw, th)
		dst := image.NewRGBA(image.Rect(0, 0, tw, th))
		draw.CatmullRom.Scale(dst, dst.Bounds(), src, crop, draw.Src, nil)
		img = dst
	}
	var buf bytes.Buffer
	mime := "image/png"
	if format == "jpeg" {
		// JPEG has no transparency: what is clear is laid on white
		flat := image.NewRGBA(img.Bounds())
		draw.Draw(flat, flat.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
		draw.Draw(flat, flat.Bounds(), img, img.Bounds().Min, draw.Over)
		mime, err = "image/jpeg", jpeg.Encode(&buf, flat, &jpeg.Options{Quality: 92})
	} else {
		err = png.Encode(&buf, img)
	}
	if err != nil {
		return pic, "", false
	}
	from := ""
	if resized {
		from = fmt.Sprintf("%dx%d", w0, h0)
	}
	return media.Picture{Mime: mime, Data: buf.Bytes()}, from, true
}

// codexTarget is the size d asks of an image drawn at w0 x h0; 0, 0 to
// keep the drawn one.
func codexTarget(d Drawing, w0, h0 int) (int, int) {
	shape := d.Shape()
	if isPixels(shape) {
		x, y, _ := strings.Cut(strings.ToLower(strings.TrimSpace(shape)), "x")
		w, _ := strconv.Atoi(strings.TrimSpace(x))
		h, _ := strconv.Atoi(strings.TrimSpace(y))
		return w, h
	}
	r := AspectOf(shape)
	if d.Tier != "" {
		if r == "" {
			r = fmt.Sprintf("%d:%d", w0, h0)
		}
		var w, h int
		fmt.Sscanf(tierPixels(d.Tier, r, true), "%dx%d", &w, &h)
		return w, h
	}
	if r == "" {
		return 0, 0
	}
	rw, rh := ratioOf(r)
	c := centreCrop(image.Rect(0, 0, w0, h0), rw, rh)
	return c.Dx(), c.Dy()
}

// ratioOf is ratio r as a width and height to crop to.
func ratioOf(r string) (int, int) {
	a, b := ratioParts(r)
	return int(a * 1000), int(b * 1000)
}

// centreCrop is the largest part of b about its centre at the ratio w:h.
func centreCrop(b image.Rectangle, w, h int) image.Rectangle {
	bw, bh := b.Dx(), b.Dy()
	cw, ch := bw, bw*h/w
	if ch > bh {
		cw, ch = bh*w/h, bh
	}
	x := b.Min.X + (bw-cw)/2
	y := b.Min.Y + (bh-ch)/2
	return image.Rect(x, y, x+cw, y+ch)
}

// codexFormat is the format an image read as kind is written in for the
// output_format asked: jpeg or png as asked, else the one drawn. There is
// no WebP or GIF encoder here: one that must be written again (resized,
// or asked as WebP of a PNG) is written as PNG.
func codexFormat(asked, kind string) string {
	switch {
	case asked == "jpeg" || asked == "png":
		return asked
	case asked == "" || asked == kind:
		return kind
	}
	return "png"
}
