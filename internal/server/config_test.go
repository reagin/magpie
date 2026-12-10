package server

import (
	"os"
	"strings"
	"testing"
)

// configure fills in the address the container listens on, and stops on a
// setting that can't be what the user meant.
func TestConfigure(t *testing.T) {
	for _, k := range []string{"MAGPIE_ADDR", "MAGPIE_TLS_CERT", "MAGPIE_TLS_KEY", "MAGPIE_DRAIN"} {
		t.Setenv(k, "")
	}
	t.Setenv("MAGPIE_ADMIN_USER", "admin")
	t.Setenv("MAGPIE_ADMIN_PASSWORD", "correct horse battery")
	if err := configure(); err != nil || os.Getenv("MAGPIE_ADDR") != defaultAddr {
		t.Fatalf("unset: %v, MAGPIE_ADDR=%q", err, os.Getenv("MAGPIE_ADDR"))
	}
	for _, c := range []struct{ key, value, says string }{
		{"MAGPIE_ADDR", "3425", "host and a port"},
		{"MAGPIE_ADDR", "0.0.0.0:99999", "port is from 1 to 65535"},
		{"MAGPIE_TLS_CERT", "/certs/cert.pem", "go together"},
		{"MAGPIE_DRAIN", "soon", "seconds"},
		{"MAGPIE_ADMIN_PASSWORD", "", "are needed"},
	} {
		t.Run(c.key, func(t *testing.T) {
			t.Setenv("MAGPIE_ADDR", "")
			t.Setenv(c.key, c.value)
			if err := configure(); err == nil || !strings.Contains(err.Error(), c.says) {
				t.Fatalf("%s=%q: %v", c.key, c.value, err)
			}
		})
	}
	t.Setenv("MAGPIE_ADDR", "127.0.0.1:8080")
	t.Setenv("MAGPIE_DRAIN", "90s")
	if err := configure(); err != nil || os.Getenv("MAGPIE_ADDR") != "127.0.0.1:8080" {
		t.Fatalf("set: %v, MAGPIE_ADDR=%q", err, os.Getenv("MAGPIE_ADDR"))
	}
}
