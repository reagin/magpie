package api

import (
	"testing"

	"github.com/yetone/magpie/internal/mcp"
)

// A server's secrets go to the page masked, and a save that sends a mask
// back keeps the secret it hides; a value the page changed is saved.
func TestMCPSecretsMasked(t *testing.T) {
	was := mcp.Server{
		Name: "search", Transport: "http", URL: "https://mcp.example.com",
		Headers:  map[string]string{"Authorization": "Bearer sk-live-0123456789abcdef"},
		Env:      map[string]string{"TOKEN": "tok-abcdefghijkl"},
		Accounts: []mcp.Account{{ID: "a1", Name: "work", Headers: map[string]string{"X-Key": "key-9876543210"}}},
		OAuth:    &mcp.OAuthApp{ClientID: "client", ClientSecret: "secret-abcdefgh123"},
	}
	out := masked(was)
	for _, v := range []string{out.Headers["Authorization"], out.Env["TOKEN"], out.Accounts[0].Headers["X-Key"], out.OAuth.ClientSecret} {
		if v == "" || v == was.Headers["Authorization"] || v == was.Env["TOKEN"] || v == "key-9876543210" || v == "secret-abcdefgh123" {
			t.Fatalf("a secret went out as it is: %+v", out)
		}
	}
	if was.Headers["Authorization"] != "Bearer sk-live-0123456789abcdef" || was.OAuth.ClientSecret != "secret-abcdefgh123" {
		t.Fatal("masking changed the server kept")
	}
	in := out
	in.Env = map[string]string{"TOKEN": out.Env["TOKEN"], "NEW": "typed-in"}
	back := unmasked(in, was)
	if back.Headers["Authorization"] != was.Headers["Authorization"] || back.Env["TOKEN"] != was.Env["TOKEN"] ||
		back.Accounts[0].Headers["X-Key"] != "key-9876543210" || back.OAuth.ClientSecret != "secret-abcdefgh123" {
		t.Fatalf("a masked value sent back wasn't the secret: %+v", back)
	}
	if back.Env["NEW"] != "typed-in" {
		t.Fatalf("a value typed in: %+v", back.Env)
	}
}
