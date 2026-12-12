package sessions

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// SessionGlob is filepath.Glob for session discovery, with directory listings
// cached by metadata. It never caches file contents or suppresses new entries.
func SessionGlob(pattern string) ([]string, error) {
	if _, err := filepath.Match(pattern, ""); err != nil {
		return nil, err
	}
	if !strings.ContainsAny(pattern, "*?[") {
		if _, err := os.Lstat(pattern); err != nil {
			return nil, nil
		}
		return []string{pattern}, nil
	}
	dir, name := filepath.Split(pattern)
	dir = filepath.Clean(dir)
	parents, err := SessionGlob(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range parents {
		for _, e := range store.ReadDirectory(p) {
			if yes, _ := filepath.Match(name, e.Name()); yes {
				out = append(out, filepath.Join(p, e.Name()))
			}
		}
	}
	return out, nil
}
