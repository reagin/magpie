package provider

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

// cursorPackage is a package as Cursor serves it: its files under one top
// folder, which the install leaves out.
func cursorPackage(t *testing.T, files map[string]string, links map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(tw.WriteHeader(&tar.Header{Name: "dist-package/", Typeflag: tar.TypeDir, Mode: 0o755}))
	for name, body := range files {
		must(tw.WriteHeader(&tar.Header{Name: "dist-package/" + name, Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(body))}))
		_, err := tw.Write([]byte(body))
		must(err)
	}
	for name, to := range links {
		must(tw.WriteHeader(&tar.Header{Name: "dist-package/" + name, Typeflag: tar.TypeSymlink, Linkname: to}))
	}
	must(tw.Close())
	must(zw.Close())
	return buf.Bytes()
}

// cursorRelease serves Cursor's installer naming version, and the package
// it names; downloads counts the packages fetched.
func cursorRelease(t *testing.T, version *atomic.Value, pkg func() []byte) (downloads *atomic.Int32) {
	t.Helper()
	downloads = new(atomic.Int32)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v := version.Load().(string)
		switch {
		case r.URL.Path == "/install":
			w.Write([]byte("#!/usr/bin/env bash\nDOWNLOAD_URL=\"" + srv.URL + "/lab/" + v + "/${OS}/${ARCH}/agent-cli-package.tar.gz\"\n"))
		case strings.HasPrefix(r.URL.Path, "/lab/"+v+"/") && strings.HasSuffix(r.URL.Path, "/agent-cli-package.tar.gz"):
			downloads.Add(1)
			w.Write(pkg())
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	old := cursorInstaller
	cursorInstaller = srv.URL + "/install"
	t.Cleanup(func() { cursorInstaller = old })
	t.Cleanup(func() { _ = os.RemoveAll(cursorRoot()) })
	return downloads
}

// The Cursor CLI is magpie's own download, kept in its runtime folder and
// found there first; a release magpie has is not fetched again, and of
// the versions before the newest only the one before it stays.
func TestCursorInstallKeepsItsOwnCopy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("magpie downloads the Cursor CLI on Linux and macOS")
	}
	var version atomic.Value
	version.Store("2026.12.01-aaaaaaa")
	downloads := cursorRelease(t, &version, func() []byte {
		return cursorPackage(t, map[string]string{"cursor-agent": "#!/bin/sh\n", "node_modules/x/index.js": "1"}, map[string]string{"agent": "cursor-agent"})
	})
	t.Setenv("PATH", t.TempDir())

	for _, v := range []string{"2026.12.01-aaaaaaa", "2026.12.05-bbbbbbb", "2026.12.10-ccccccc"} {
		version.Store(v)
		got, err := installCursorAgent(context.Background())
		if err != nil || got != v {
			t.Fatalf("installCursorAgent = %q, %v; want %s", got, err, v)
		}
	}
	if n := downloads.Load(); n != 3 {
		t.Errorf("downloaded %d packages, want 3", n)
	}
	if _, err := installCursorAgent(context.Background()); err != nil || downloads.Load() != 3 {
		t.Errorf("installing the release magpie has: %v, %d downloads", err, downloads.Load())
	}

	want := filepath.Join(cursorRoot(), "2026.12.10-ccccccc", "cursor-agent")
	if p := CursorExecutable(); p != want {
		t.Errorf("CursorExecutable() = %q, want magpie's download %q", p, want)
	}
	if v := CursorClientVersion(); v != "cli-2026.12.10-ccccccc" {
		t.Errorf("CursorClientVersion() = %q", v)
	}
	if _, err := os.Stat(filepath.Join(cursorRoot(), "2026.12.10-ccccccc", "node_modules", "x", "index.js")); err != nil {
		t.Errorf("the package's files aren't all there: %v", err)
	}
	ents, _ := os.ReadDir(cursorRoot())
	var kept []string
	for _, e := range ents {
		kept = append(kept, e.Name())
	}
	if strings.Join(kept, " ") != "2026.12.05-bbbbbbb 2026.12.10-ccccccc" {
		t.Errorf("kept %v, want the newest and the one before it", kept)
	}
}

// A package naming a file or a link outside its folder is refused, and
// nothing of it is kept.
func TestCursorInstallRefusesAPackageThatLeadsOut(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("magpie downloads the Cursor CLI on Linux and macOS")
	}
	for name, pkg := range map[string]func() []byte{
		"a file": func() []byte {
			return cursorPackage(t, map[string]string{"cursor-agent": "#!/bin/sh\n", "../../escaped": "x"}, nil)
		},
		"a link": func() []byte {
			return cursorPackage(t, map[string]string{"cursor-agent": "#!/bin/sh\n"}, map[string]string{"out": "../../../etc"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			var version atomic.Value
			version.Store("2026.12.10-ccccccc")
			cursorRelease(t, &version, pkg)
			if _, err := installCursorAgent(context.Background()); err == nil {
				t.Fatal("installCursorAgent took a package that leads outside its folder")
			}
			if p, _ := cursorDownloaded(); p != "" {
				t.Errorf("kept %s", p)
			}
			ents, _ := os.ReadDir(cursorRoot())
			if len(ents) != 0 {
				t.Errorf("left %d entries in %s", len(ents), cursorRoot())
			}
		})
	}
}
