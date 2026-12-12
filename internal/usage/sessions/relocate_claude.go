package sessions

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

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
	out, err := relocateClaudeProject(root, target, in)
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

func relocateClaudeProject(root, target string, in claude.Relocation) (claude.RelocationResult, error) {
	out := claude.RelocationResult{From: in.From, To: in.To, WSL: in.WSL}
	from, to, err := claude.RelocationPaths(in)
	if err != nil {
		return out, err
	}
	if fi, err := os.Stat(target); err != nil || !fi.IsDir() {
		return out, errors.New("the target project directory does not exist")
	}
	projects := filepath.Join(root, "projects")
	source, dest := filepath.Join(projects, from), filepath.Join(projects, to)
	for _, dir := range []string{projects, source} {
		fi, err := os.Lstat(dir)
		if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			return out, errors.New("source project storage is missing or is a symbolic link")
		}
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		return out, errors.New("target Claude project storage already exists; nothing was changed")
	}
	transform := func(rel string, b []byte) ([]byte, bool, error) {
		main := filepath.Dir(rel) == "." && strings.HasSuffix(rel, ".jsonl")
		sub := filepath.Base(filepath.Dir(rel)) == "subagents" && strings.HasSuffix(rel, ".jsonl")
		if main || sub {
			next, found, err := claude.RelocateJSONL(b, in.From, in.To, main)
			if err != nil {
				return nil, false, fmt.Errorf("%s: %w", rel, err)
			}
			if main && !found {
				return nil, false, fmt.Errorf("%s has no project cwd; cannot safely relocate it", rel)
			}
			return next, main, nil
		}
		if rel == "sessions-index.json" {
			// WSL indexes contain Linux paths, not the host's UNC paths.
			indexSource, indexDest := source, dest
			if in.WSL != "" {
				volume := filepath.VolumeName(root)
				if volume == "" {
					return nil, false, errors.New("cannot resolve the WSL index's Linux path")
				}
				linuxRoot := filepath.ToSlash(strings.TrimPrefix(root, volume))
				indexSource = path.Join(linuxRoot, "projects", from)
				indexDest = path.Join(linuxRoot, "projects", to)
			}
			next, err := claude.RelocateIndex(b, indexSource, indexDest, in.From, in.To)
			return next, false, err
		}
		return b, false, nil
	}
	var files []claude.RelocationFile
	hash := sha256.New()
	fmt.Fprintf(hash, "%q %q %q %q\n", root, in.From, in.To, in.WSL)
	err = filepath.WalkDir(source, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() && !fi.Mode().IsRegular() {
			return errors.New("project storage contains a symbolic link or special file")
		}
		if time.Since(fi.ModTime()) < store.ActiveWindow {
			return store.ErrActive
		}
		rel, err := filepath.Rel(source, p)
		if err != nil {
			return err
		}
		fmt.Fprintf(hash, "%q %d %d %d\n", rel, fi.Size(), fi.ModTime().UnixNano(), fi.Mode())
		if fi.IsDir() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		hash.Write(b)
		out.Files++
		out.Bytes += int64(len(b))
		_, main, err := transform(rel, b)
		if err != nil {
			return err
		}
		if main {
			out.Sessions++
		}
		if in.Token != "" {
			files = append(files, claude.RelocationFile{Name: rel, Mod: fi.ModTime(), Mode: fi.Mode().Perm()})
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	if out.Sessions == 0 {
		return out, errors.New("no Claude Code sessions found in this project")
	}
	out.Token = fmt.Sprintf("%x", hash.Sum(nil))
	if in.Token == "" {
		return out, nil
	}
	if in.Token != out.Token {
		return out, errors.New("project files changed; preview the relocation again")
	}
	// Stage beside the config's projects directory so publishing and backing
	// up use same-filesystem renames. Backups are outside the session scanner.
	backupRoot := filepath.Join(root, "magpie-relocations")
	if err := os.MkdirAll(backupRoot, 0o700); err != nil {
		return out, err
	}
	if fi, err := os.Lstat(backupRoot); err != nil || !fi.IsDir() {
		return out, errors.New("backup location is not a regular directory")
	}
	backup, err := os.MkdirTemp(backupRoot, "project-")
	if err != nil {
		return out, err
	}
	stage := filepath.Join(backup, "staged")
	if err := os.Mkdir(stage, 0o700); err != nil {
		return out, err
	}
	for _, f := range files {
		p := filepath.Join(stage, f.Name)
		b, err := os.ReadFile(filepath.Join(source, f.Name))
		if err != nil {
			return out, err
		}
		b, _, err = transform(f.Name, b)
		if err != nil {
			return out, err
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return out, err
		}
		if err := os.WriteFile(p, b, f.Mode); err != nil {
			return out, err
		}
		if err := os.Chtimes(p, f.Mod, f.Mod); err != nil {
			return out, err
		}
	}
	// Recheck after staging, before touching any originals.
	check := in
	check.Token = ""
	fresh, err := relocateClaudeProject(root, target, check)
	if err != nil {
		return out, err
	}
	if fresh.Token != out.Token {
		return out, errors.New("project files changed during staging; originals were not moved")
	}
	manifest, _ := json.MarshalIndent(map[string]any{
		"from": source, "to": dest, "projectFrom": in.From, "projectTo": in.To,
		"original": filepath.Join(backup, "original"), "preview": out,
	}, "", "  ")
	if err := os.WriteFile(filepath.Join(backup, "manifest.json"), manifest, 0o600); err != nil {
		return out, err
	}
	if err := claude.PublishRelocation(source, dest, backup); err != nil {
		return out, err
	}
	out.Backup = backup
	return out, nil
}
