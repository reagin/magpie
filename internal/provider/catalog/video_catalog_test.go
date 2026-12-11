package catalog

import (
	"slices"
	"testing"
)

// A video catalog is read in OpenRouter's shape and in AIHubMix's alike:
// each model makes videos, its name without the vendor's prefix, its
// inputs as kinds and the day it came out.
func TestParseVideoCatalogShapes(t *testing.T) {
	openRouter := parseVideoCatalog([]byte(`{"data":[{"id":"google/veo-3.1","name":"Google: Veo 3.1","created":1763337600,"input_modalities":[{"type":"text"},{"type":"image"}]}]}`))
	aihubmix := parseVideoCatalog([]byte(`{"success":true,"data":[{"model_id":"happywan","model_name":"Happywan","types":"video","input_modalities":"text,image,video,audio","release_date":"2026-12-8"}]}`))
	if len(openRouter) != 1 || len(aihubmix) != 1 {
		t.Fatalf("read %v and %v", openRouter, aihubmix)
	}
	or, ah := openRouter[0], aihubmix[0]
	if or.ID != "google/veo-3.1" || or.Name != "Veo 3.1" || !or.Films || or.Released != "2025-11-17" || !slices.Contains(or.InputModalities, "image") {
		t.Fatalf("OpenRouter's %+v", or)
	}
	if ah.ID != "happywan" || ah.Name != "Happywan" || !ah.Films || ah.Released != "2026-12-08" || !slices.Contains(ah.InputModalities, "image") {
		t.Fatalf("AIHubMix's %+v", ah)
	}
}
