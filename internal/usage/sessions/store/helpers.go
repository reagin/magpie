package store

import (
	"net/url"
	"os"
	"path/filepath"
)

// SameDir says whether a and b are one folder, however spelled: a Codex
// home reached through a link, or in another case on Windows.
func SameDir(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	fa, err := os.Stat(a)
	if err != nil {
		return false
	}
	fb, err := os.Stat(b)
	return err == nil && os.SameFile(fa, fb)
}

func TypeAfter(b, key []byte) string {
	return string(TypeAfterBytes(b, key))
}

// SQLiteURL is a database's file: URL with query q.
func SQLiteURL(path, q string) string {
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: q}
	if len(u.Path) >= 2 && u.Path[1] == ':' {
		u.Path = "/" + u.Path
	}
	return u.String()
}
