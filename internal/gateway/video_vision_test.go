package gateway

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

func watchCall(args map[string]string) string {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 5, "method": "tools/call", "params": map[string]any{"name": mcpserver.VideoVisionTool, "arguments": args}})
	return string(b)
}

// analyze_video watches a video with the first model a provider serves
// that takes video (none that takes images alone), as a video_url part of
// a chat: a data URL or a file on this computer sent as data, a URL as it
// is, with what the agent asks. A pick in Settings that takes no video
// isn't used; one turned off lists no tool and says how to turn it on.
func TestVideoMCPWatches(t *testing.T) {
	fresh(t)
	noVision(t)
	up, upSrv := videoUp(t)
	saveVideoProvider(t, provider.Provider{ID: "chat", Name: "Chat", Chat: upSrv.URL + "/v1", Key: "k", Models: []string{"t", "v", "u"}}, upSrv.URL+"/v1")
	s := serverOf(t)
	h := lanGuard(s.Handler())
	const here = "127.0.0.1:50000"

	if got := VideoSeers(); !slices.Equal(got, []string{"chat/v"}) {
		t.Fatalf("models that take video: %v", got)
	}
	list := readMCP(t, visionPost(h, here, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`))
	if len(list.Result.Tools) != 1 || list.Result.Tools[0].Name != mcpserver.VideoVisionTool || !slices.Equal(list.Result.Tools[0].InputSchema.Required, []string{"video"}) {
		t.Fatalf("tools/list with image recognition off: %+v", list)
	}

	data := "data:video/mp4;base64," + videoData
	if m := readMCP(t, visionPost(h, here, watchCall(map[string]string{"video": data, "prompt": "What breaks at the end?"}))); m.Result.IsError || m.Result.Content[0].Text != "ok" {
		t.Fatalf("a data URL: %+v", m)
	}
	file := filepath.Join(t.TempDir(), "repro.mov")
	if err := os.WriteFile(file, []byte("\x00\x00\x00\x14ftypqt  "), 0o644); err != nil {
		t.Fatal(err)
	}
	if m := readMCP(t, visionPost(h, here, watchCall(map[string]string{"video": file}))); m.Result.IsError {
		t.Fatalf("a file: %+v", m)
	}
	if m := readMCP(t, visionPost(h, here, watchCall(map[string]string{"video": "https://videos.example/demo.mp4"}))); m.Result.IsError {
		t.Fatalf("a URL: %+v", m)
	}
	bodies, models := up.sent()
	if len(bodies) != 3 || !slices.Equal(models, []string{"v", "v", "v"}) {
		t.Fatalf("upstream was sent %d bodies for %v", len(bodies), models)
	}
	if !strings.Contains(bodies[0], `{"type":"video_url","video_url":{"url":"`+data+`"}}`) || !strings.Contains(bodies[0], "What breaks at the end?") || !strings.Contains(bodies[0], "answer what it asks about the video") {
		t.Fatalf("a data URL was sent as %s", bodies[0])
	}
	if !strings.Contains(bodies[1], `"url":"data:video/quicktime;base64,`) || !strings.Contains(bodies[1], "scene by scene") && !strings.Contains(bodies[1], "Describe this video.") {
		t.Fatalf("a file was sent as %.300s", bodies[1])
	}
	if !strings.Contains(bodies[2], `"url":"https://videos.example/demo.mp4"`) {
		t.Fatalf("a URL was sent as %.300s", bodies[2])
	}

	for name, video := range map[string]string{
		"a relative path": "clips/repro.mp4",
		"an image":        "data:image/png;base64,iVBORw0KGgo=",
		"nothing":         " ",
	} {
		if m := readMCP(t, visionPost(h, here, watchCall(map[string]string{"video": video}))); !m.Result.IsError {
			t.Errorf("%s: %+v", name, m)
		}
	}

	// a pick that takes no video is passed over for one that does
	st := settings.Load()
	st.VideoVision = "chat/t"
	if err := settings.Save(st); err != nil {
		t.Fatal(err)
	}
	if m, ok := videoSeer(); !ok || m != "chat/v" || VideoSeerMissing() != "chat/t" {
		t.Fatalf("a pick that takes no video: %q %v, missing %q", m, ok, VideoSeerMissing())
	}
	st.VideoVision = "off"
	if err := settings.Save(st); err != nil {
		t.Fatal(err)
	}
	if list = readMCP(t, visionPost(h, here, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)); len(list.Result.Tools) != 0 {
		t.Fatalf("listed while off: %+v", list)
	}
	if m := readMCP(t, visionPost(h, here, watchCall(map[string]string{"video": data}))); !m.Result.IsError || !strings.Contains(m.Result.Content[0].Text, "Video recognition is off") {
		t.Fatalf("off: %+v", m)
	}
}
