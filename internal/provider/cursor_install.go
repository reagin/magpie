package provider

// gateway: the Cursor CLI the Cursor subscription signs in and asks
// through is magpie's own, as Claude Code's is (claudecode.Root): kept in
// magpie's runtime folder (appdir.Runtime), one folder per version, never
// on PATH nor in ~/.local, and kept at Cursor's newest release while magpie
// serves. Cursor's installer (https://cursor.com/install) is read for the
// version and its package's address, and is never run: the package is
// unpacked as the installer unpacks it (tar --strip-components=1).

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/lazyre"
)

// cursorInstaller is the page Cursor's installer is served from; a var so
// tests can point it elsewhere.
var cursorInstaller = "https://cursor.com/install"

// cursorPackageRe finds the package's address in the installer, its
// version in the first group: …/lab/<version>/${OS}/${ARCH}/agent-cli-package.tar.gz.
var cursorPackageRe = lazyre.New(`https?://[^"'\s]+/lab/([^/"'\s]+)/\$\{OS\}/\$\{ARCH\}/agent-cli-package\.tar\.gz`)

// cursorMaxPackage bounds what a package unpacks to (~170 MB packed).
const cursorMaxPackage = 2 << 30

// cursorRoot is where magpie keeps the Cursor CLI, one folder per version.
func cursorRoot() string { return appdir.Runtime("cursor-agent") }

// cursorDownloaded is the Cursor CLI magpie downloaded and its version, or
// "" when there is none: the newest of cursorRoot's versions with the
// program in it.
func cursorDownloaded() (path, version string) {
	ents, err := os.ReadDir(cursorRoot())
	if err != nil {
		return "", ""
	}
	for _, e := range ents {
		v := e.Name()
		if !e.IsDir() || !cursorVersionRe.MatchString(v) {
			continue
		}
		p := filepath.Join(cursorRoot(), v, "cursor-agent")
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			continue
		}
		if v > version {
			path, version = p, v
		}
	}
	return path, version
}

// cursorPlatform is the installer's name for this OS and CPU.
func cursorPlatform(goos, goarch string) (osName, arch string, err error) {
	switch goos {
	case "linux", "darwin":
		osName = goos
	default:
		return "", "", fmt.Errorf("magpie downloads the Cursor CLI on Linux and macOS only, not %s", goos)
	}
	switch goarch {
	case "amd64":
		arch = "x64"
	case "arm64":
		arch = "arm64"
	default:
		return "", "", fmt.Errorf("the Cursor CLI has no build for %s/%s", goos, goarch)
	}
	return osName, arch, nil
}

// cursorLatest is Cursor's newest release, read off its installer: the
// version and the package's address for this platform.
func cursorLatest(ctx context.Context) (version, url string, err error) {
	osName, arch, err := cursorPlatform(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return "", "", err
	}
	b, err := cursorGet(ctx, cursorInstaller, 1<<20)
	if err != nil {
		return "", "", err
	}
	m := cursorPackageRe.FindStringSubmatch(string(b))
	if m == nil || !cursorVersionRe.MatchString(m[1]) {
		return "", "", errors.New("Cursor's installer names no package magpie can read")
	}
	url = strings.NewReplacer("${OS}", osName, "${ARCH}", arch).Replace(m[0])
	return m[1], url, nil
}

func cursorGet(ctx context.Context, u string, limit int64) ([]byte, error) {
	res, err := cursorOpen(ctx, u)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	return io.ReadAll(io.LimitReader(res.Body, limit))
}

func cursorOpen(ctx context.Context, u string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("%s: %s", u, res.Status)
	}
	return res, nil
}

// installCursorAgent puts Cursor's newest release in cursorRoot, unless
// it is there already, and says which version magpie has now.
func installCursorAgent(ctx context.Context) (string, error) {
	v, url, err := cursorLatest(ctx)
	if err != nil {
		return "", err
	}
	if _, have := cursorDownloaded(); have != "" && have >= v {
		return have, nil
	}
	root := cursorRoot()
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(root, ".tmp-"+v+"-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	if err := cursorUnpack(ctx, url, tmp); err != nil {
		return "", fmt.Errorf("Cursor CLI %s: %w", v, err)
	}
	if st, err := os.Stat(filepath.Join(tmp, "cursor-agent")); err != nil || st.IsDir() {
		return "", fmt.Errorf("Cursor CLI %s: the package has no cursor-agent", v)
	}
	final := filepath.Join(root, v)
	_ = os.RemoveAll(final)
	if err := os.Rename(tmp, final); err != nil {
		return "", err
	}
	cursorPrune(v)
	return v, nil
}

// cursorUnpack unpacks the package at url into dir, its first folder
// left out, as the installer's tar --strip-components=1 does. Nothing is
// written outside dir: a name or link that would lead out is refused.
func cursorUnpack(ctx context.Context, url, dir string) error {
	res, err := cursorOpen(ctx, url)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	zr, err := gzip.NewReader(res.Body)
	if err != nil {
		return err
	}
	tr := tar.NewReader(zr)
	var total int64
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		// the package's names are slashed: its top folder is left out
		_, rest, cut := strings.Cut(strings.TrimPrefix(h.Name, "./"), "/")
		if !cut || strings.Trim(rest, "/") == "" {
			continue
		}
		name := filepath.FromSlash(rest)
		to, ok := within(dir, name)
		if !ok {
			return fmt.Errorf("the package names %q, outside its folder", h.Name)
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(to, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			total += h.Size
			if total > cursorMaxPackage {
				return errors.New("the package unpacks to more than magpie takes")
			}
			if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
				return err
			}
			f, err := os.OpenFile(to, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, os.FileMode(h.Mode)&0o755|0o600)
			if err != nil {
				return err
			}
			_, err = io.Copy(f, io.LimitReader(tr, h.Size))
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		case tar.TypeSymlink:
			if filepath.IsAbs(h.Linkname) {
				return fmt.Errorf("the package links %q outside its folder", h.Name)
			}
			if _, ok := within(dir, filepath.Join(filepath.Dir(name), filepath.FromSlash(h.Linkname))); !ok {
				return fmt.Errorf("the package links %q outside its folder", h.Name)
			}
			if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(h.Linkname, to); err != nil {
				return err
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
}

// within is dir/name when that stays in dir.
func within(dir, name string) (string, bool) {
	to := filepath.Join(dir, name)
	rel, err := filepath.Rel(dir, to)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return to, true
}

// cursorPrune removes the versions before the one kept and the one before
// it: a cursor-agent started on that one may still be running. Unpacks
// left behind by a magpie that stopped part way go too.
func cursorPrune(kept string) {
	ents, _ := os.ReadDir(cursorRoot())
	var vs []string
	for _, e := range ents {
		n := e.Name()
		switch {
		case e.IsDir() && strings.HasPrefix(n, ".tmp-") && !strings.HasPrefix(n, ".tmp-"+kept+"-"):
			_ = os.RemoveAll(filepath.Join(cursorRoot(), n))
		case e.IsDir() && cursorVersionRe.MatchString(n) && n < kept:
			vs = append(vs, n)
		}
	}
	slices.Sort(vs)
	for i, v := range vs {
		if i < len(vs)-1 {
			_ = os.RemoveAll(filepath.Join(cursorRoot(), v))
		}
	}
}

// When KeepCursorCurrent first looks, and how often after that; vars for
// tests.
var (
	cursorKeepFirst = time.Minute
	cursorKeepEvery = 6 * time.Hour
)

// KeepCursorCurrent keeps the Cursor CLI magpie downloaded at Cursor's
// newest release while magpie serves, as claudecode.KeepCurrent keeps
// Claude Code: Cursor's API turns away a version it no longer supports.
// It does nothing when magpie downloaded none.
func KeepCursorCurrent(ctx context.Context) {
	t := time.NewTimer(cursorKeepFirst)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if _, was := cursorDownloaded(); was != "" {
			if now, err := installCursorAgent(ctx); err != nil {
				log.Printf("Cursor CLI: keeping magpie's download current: %v", err)
			} else if now != was {
				log.Printf("Cursor CLI: magpie's download updated from %s to %s", was, now)
			}
		}
		t.Reset(cursorKeepEvery)
	}
}
