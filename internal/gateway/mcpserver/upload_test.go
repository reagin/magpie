package mcpserver

import "testing"

// A file sent with no name or type is known by its bytes: the formats the
// tools take that net/http's sniffing misses are read too.
func TestSniffMedia(t *testing.T) {
	ftyp := func(brand string) []byte { return []byte("\x00\x00\x00\x18ftyp" + brand + "\x00\x00\x00\x00") }
	for _, c := range []struct {
		b    []byte
		want string
	}{
		{ftyp("qt  "), "video/quicktime"},
		{ftyp("M4A "), "audio/mp4"},
		{ftyp("isom"), "video/mp4"},
		{ftyp("3gp5"), "video/3gpp"},
		{[]byte("\x1a\x45\xdf\xa3\x9f\x42\x82\x88matroska"), "video/x-matroska"},
		{[]byte("\x1a\x45\xdf\xa3\x9f\x42\x82\x84webm"), "video/webm"},
		{[]byte("fLaC\x00\x00\x00\x22"), "audio/flac"},
		{[]byte("\xff\xfb\x90\x64\x00"), "audio/mpeg"},
		{[]byte("ID3\x04\x00\x00\x00\x00\x00\x00"), "audio/mpeg"},
		{[]byte("RIFF\x24\x00\x00\x00WAVEfmt "), "audio/wave"},
	} {
		if got := SniffMedia(c.b); got != c.want {
			t.Errorf("% x: %s, want %s", c.b[:8], got, c.want)
		}
	}
}
