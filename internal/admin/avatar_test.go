package admin

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
)

// The signed-in user's picture: a photo sent is kept as its centred
// square at 256px, at an address the session names that changes with it,
// and is taken away again; what isn't an image is refused.
func TestAvatar(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	h := New(creds, http.NotFoundHandler(), fstest.MapFS{}).Handler()
	c := sessionCookie(t, call(t, h, "POST", Prefix+"api/login", `{"user":"admin","password":"correct horse battery"}`))
	session := func() map[string]string {
		t.Helper()
		var s map[string]string
		json.Unmarshal(call(t, h, "GET", Prefix+"api/session", "", c).Body.Bytes(), &s)
		return s
	}
	if s := session(); s["avatar"] != "" {
		t.Fatal("a picture before one was sent:", s)
	}

	photo := image.NewRGBA(image.Rect(0, 0, 300, 200))
	for x := range 300 {
		for y := range 200 {
			photo.Set(x, y, color.RGBA{uint8(x), uint8(y), 90, 255})
		}
	}
	var raw bytes.Buffer
	png.Encode(&raw, photo)
	body := `{"image":"data:image/png;base64,` + base64.StdEncoding.EncodeToString(raw.Bytes()) + `"}`
	if w := call(t, h, "POST", Prefix+"api/avatar", body, c); w.Code != 200 {
		t.Fatalf("sent: %d %s", w.Code, w.Body)
	}
	at := session()["avatar"]
	if !strings.HasPrefix(at, Prefix+"api/avatar?v=") {
		t.Fatal("no address for the picture:", at)
	}
	w := call(t, h, "GET", at, "", c)
	img, err := jpeg.Decode(w.Body)
	if w.Code != 200 || err != nil || img.Bounds().Dx() != 256 || img.Bounds().Dy() != 256 {
		t.Fatalf("kept as %d %v %v", w.Code, err, img)
	}
	if w := call(t, h, "GET", at, ""); w.Code != http.StatusUnauthorized {
		t.Fatal("the picture shown to no one signed in:", w.Code)
	}

	notImage := `{"image":"data:image/png;base64,` + base64.StdEncoding.EncodeToString([]byte("<svg onload=alert(1)>")) + `"}`
	if w := call(t, h, "POST", Prefix+"api/avatar", notImage, c); w.Code != http.StatusBadRequest {
		t.Fatal("not an image, taken:", w.Code)
	}
	if w := call(t, h, "POST", Prefix+"api/avatar", `{"image":""}`, c); w.Code != 200 || session()["avatar"] != "" {
		t.Fatal("the picture was not taken away:", w.Code)
	}
}
