// Package cache stores the quota snapshot on disk and reads it back.
// The file holds the report JSON only. It does not hold credentials.
package cache

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/mariandotg/riserva/internal/quota"
)

const noData = "riserva: no data\n"

// Path is $XDG_CACHE_HOME/riserva/status.json, or ~/.cache/riserva/status.json.
func Path() (string, error) {
	dir := os.Getenv("XDG_CACHE_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".cache")
	}
	return filepath.Join(dir, "riserva", "status.json"), nil
}

// Write stores snap as the same JSON as status --json.
// The directory is created at 0700 and the file at 0600.
// The bytes land in a temp file in that directory and are renamed into place,
// so a reader sees the previous file or the new one.
func Write(snap quota.Snapshot) error {
	path, err := Path()
	if err != nil {
		return err
	}
	raw, err := snap.JSON()
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".status-*.json")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(raw); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Read parses the cache. A missing or invalid file is an error.
func Read() (quota.Snapshot, error) {
	path, err := Path()
	if err != nil {
		return quota.Snapshot{}, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return quota.Snapshot{}, err
	}
	var snap quota.Snapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return quota.Snapshot{}, err
	}
	return snap, nil
}

// Load returns the cache when live is false, the cache is fresh, and at
// least one provider is ok. Zero ok providers is not served, so status and
// get_quota query live. line does not use Load.
func Load(ctx context.Context, live bool, providers func() []quota.Provider) quota.Snapshot {
	if !live {
		if snap, err := Read(); err == nil && snap.Fresh(time.Now()) && hasOK(snap) {
			return snap
		}
	}
	return quota.Collect(ctx, quota.FetchTimeout, providers())
}

func hasOK(snap quota.Snapshot) bool {
	for _, r := range snap.Providers {
		if r.Status == quota.StatusOK {
			return true
		}
	}
	return false
}

// Show is the text `riserva line` prints. It reads the cache and nothing else.
// A stale cache keeps the line and adds " (stale)". A missing or unreadable
// cache is "riserva: no data".
func Show(now time.Time) string {
	snap, err := Read()
	if err != nil {
		return noData
	}
	text := snap.Line(now)
	if text == "" {
		return noData
	}
	if !snap.Fresh(now) {
		text += " (stale)"
	}
	return text + "\n"
}
