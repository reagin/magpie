package main

import "testing"

func TestInitialisms(t *testing.T) {
	for in, want := range map[string]string{
		"Id": "ID", "Url": "URL", "IdOptional": "IDOptional", "ApiKey": "APIKey",
		"Identity": "Identity", "Uidx": "Uidx", "ShowUi": "ShowUI", "Urls": "Urls",
		"CallId2": "CallID2", "Tui": "TUI", "Sidecar": "Sidecar",
	} {
		if got := initialisms(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}
