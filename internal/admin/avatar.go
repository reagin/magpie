package admin

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // WebP for image.Decode

	"github.com/yetone/magpie/internal/platform/steady"
	"github.com/yetone/magpie/internal/settings"
)

const (
	// maxAvatarUpload caps the image sent; the page sends a 256px PNG
	maxAvatarUpload = 2 << 20
	// maxAvatarSide is checked from the header before decoding, since a
	// tiny file can declare a canvas that would fill the memory
	maxAvatarSide = 4096
	// avatarSide is the edge of the square the avatar is kept at
	avatarSide = 256
)

var errAvatarFormat = errors.New("the picture is a PNG, JPEG or WebP image")

// avatarPath is the signed-in user's picture, beside magpie's settings:
// the user is the environment's (Credentials), so the picture is the
// one thing of theirs magpie keeps.
func avatarPath() string { return filepath.Join(settings.Dir(), "admin-avatar") }

// normalizeAvatar decodes a picture sent and draws its centred square
// again at 256px: only its pixels are kept, so metadata and anything
// appended to the file go, and what isn't a well-formed PNG, JPEG or WebP
// is refused. A photo is kept as a JPEG, one with transparency as a PNG.
func normalizeAvatar(raw []byte) ([]byte, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	// the sniffer agrees with the decoder, so a file that only starts
	// like an image doesn't pass for one
	if err != nil || http.DetectContentType(raw) != "image/"+format {
		return nil, errAvatarFormat
	}
	if cfg.Width > maxAvatarSide || cfg.Height > maxAvatarSide {
		return nil, fmt.Errorf("the picture is at most %d × %d pixels", maxAvatarSide, maxAvatarSide)
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, errAvatarFormat
	}
	b := src.Bounds()
	side := min(b.Dx(), b.Dy())
	square := image.Rect(0, 0, side, side).Add(b.Min).Add(image.Pt((b.Dx()-side)/2, (b.Dy()-side)/2))
	dst := image.NewRGBA(image.Rect(0, 0, avatarSide, avatarSide))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, square, draw.Src, nil)
	var out bytes.Buffer
	if dst.Opaque() {
		err = jpeg.Encode(&out, dst, &jpeg.Options{Quality: 90})
	} else {
		err = png.Encode(&out, dst)
	}
	return out.Bytes(), err
}

// sessionJSON is who is signed in, and where their picture is: a path
// that changes with it, so it may be kept as long as it is the same; ""
// for none.
func (a *Admin) sessionJSON() map[string]string {
	out := map[string]string{"user": a.creds.User, "avatar": ""}
	if st, err := os.Stat(avatarPath()); err == nil {
		out["avatar"] = Prefix + "api/avatar?v=" + strconv.FormatInt(st.ModTime().UnixMilli(), 36)
	}
	return out
}

func (a *Admin) avatar(w http.ResponseWriter, r *http.Request) {
	b, err := os.ReadFile(avatarPath())
	if err != nil {
		writeError(w, http.StatusNotFound, "no picture")
		return
	}
	h := w.Header()
	h.Set("Content-Type", http.DetectContentType(b))
	h.Set("Cache-Control", "private, max-age=31536000, immutable")
	w.Write(b)
}

// setAvatar keeps the picture sent as a data URL, or takes it away when
// none is sent.
func (a *Admin) setAvatar(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Image string `json:"image"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxAvatarUpload*4/3+1024)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "send the picture as a data URL, at most 2 MB")
		return
	}
	if in.Image == "" {
		if err := os.Remove(avatarPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, a.sessionJSON())
		return
	}
	_, data, ok := strings.Cut(in.Image, ";base64,")
	if !ok || !strings.HasPrefix(in.Image, "data:image/") {
		writeError(w, http.StatusBadRequest, errAvatarFormat.Error())
		return
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil || len(raw) > maxAvatarUpload {
		writeError(w, http.StatusBadRequest, "send the picture as a data URL, at most 2 MB")
		return
	}
	out, err := normalizeAvatar(raw)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := os.MkdirAll(settings.Dir(), 0o700); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := steady.WriteFile(avatarPath(), out, 0o600); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, a.sessionJSON())
}
