package api

import (
	"testing"
	"time"
)

// The built-in tools' settings the MCP page opens to are saved through
// the settings API: web search's count and switches, and the video
// timeout, which is kept apart from the image one and in its bounds.
func TestBuiltinToolSettingsSaved(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	s, err := applySettings([]byte(`{"searchCount":9,"searchAll":true,"searchFetch":true,"videoTimeout":12,"imageTimeout":3}`))
	if err != nil {
		t.Fatal(err)
	}
	if s.SearchCount != 9 || !s.SearchAll || !s.SearchFetch || s.VideoWait() != 12*time.Minute || s.ImageWait() != 3*time.Minute {
		t.Fatalf("saved as %+v", s)
	}
	if _, err := applySettings([]byte(`{"videoTimeout":61}`)); err == nil {
		t.Fatal("61 minutes accepted")
	}
	if _, err := applySettings([]byte(`{"searchCount":21}`)); err == nil {
		t.Fatal("21 results accepted")
	}
}
