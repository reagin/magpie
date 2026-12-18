package gateway

import (
	"testing"

	"github.com/yetone/magpie/internal/gateway/mcpserver"
)

// Each kind of file a tool made has room of its own: read-aloud audio
// doesn't push the images out, and the oldest of a kind goes first.
func TestMediaKindsKeepTheirOwnRoom(t *testing.T) {
	fresh(t)
	s := serverOf(t)
	was := mcpserver.FilesMost
	t.Cleanup(func() { mcpserver.FilesMost = was })
	mcpserver.FilesMost = map[string]int{"image": 10, "audio": 10}
	img, _ := s.mediaKeep(make([]byte, 6), "image/png", "", "image")
	for range 3 {
		s.mediaKeep(make([]byte, 6), "audio/mpeg", "", "audio")
	}
	if _, _, ok := s.mediaFile(img); !ok {
		t.Fatal("audio pushed an image out")
	}
	last, _ := s.mediaKeep(make([]byte, 6), "image/png", "", "image")
	if _, _, ok := s.mediaFile(img); ok {
		t.Fatal("the oldest image is kept past its kind's room")
	}
	s.mediaStore.Mu.Lock()
	images, audio := s.mediaStore.Bytes["image"], s.mediaStore.Bytes["audio"]
	s.mediaStore.Mu.Unlock()
	if _, _, ok := s.mediaFile(last); !ok || images != 6 || audio != 6 {
		t.Fatalf("kept %d bytes of images, %d of audio", images, audio)
	}
}
