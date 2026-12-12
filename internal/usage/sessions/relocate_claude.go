package sessions

import (
	"errors"
	"path/filepath"
	"strings"

	"github.com/yetone/magpie/internal/usage/sessions/claude"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// RelocateClaudeProject does not touch Desktop's stores, global history, or
// session-ID-keyed files (file-history, todos and session-env). IDs stay intact.
// Clients must be closed: the in-process lock cannot exclude Claude itself.
func RelocateClaudeProject(in claude.Relocation) (claude.RelocationResult, error) {
	// gateway mode touches no agent's files here (OwnOff)
	if store.IsOwnOff() {
		return claude.RelocationResult{}, ErrNotRead
	}
	store.ChangeMu.Lock()
	defer store.ChangeMu.Unlock()
	store.Mu.Lock()
	defer store.Mu.Unlock()
	root, target, err := claudeRelocationRoot(in)
	if err != nil {
		return claude.RelocationResult{}, err
	}
	out, err := claude.RelocateProject(root, target, in)
	if err == nil && out.Backup != "" {
		// Discard both parses and directory listings after their paths change.
		store.Cache, store.Loaded = nil, false
		store.CacheGeneration++
		store.DirectoryCache.Lock()
		store.DirectoryCache.Entries = map[string]store.DirectoryEntry{}
		store.DirectoryCache.Unlock()
		resetCalls()
		wslReset()
	}
	return out, err
}

func claudeRelocationRoot(in claude.Relocation) (string, string, error) {
	if in.WSL == "" {
		return ClaudeDir(), in.To, nil
	}
	if WSLHomes != nil {
		for _, h := range WSLHomes() {
			if h.Distro != in.WSL {
				continue
			}
			if !h.Running {
				return "", "", errors.New("start the WSL distribution before relocating sessions")
			}
			// Windows opens the Linux path through the selected distro, never
			// through the host's current drive or another distro.
			volume := filepath.VolumeName(h.Home)
			if volume == "" || !strings.HasPrefix(volume, `\\`) {
				return "", "", errors.New("WSL filesystem root is unavailable")
			}
			return filepath.Join(h.Home, ".claude"), filepath.Join(volume, filepath.FromSlash(in.To)), nil
		}
	}
	return "", "", errors.New("unknown WSL distribution")
}
