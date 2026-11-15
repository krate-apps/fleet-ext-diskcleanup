package main

import (
	"path/filepath"
	"strings"
	"time"
)

const (
	kindError   = "error"
	kindMissing = "missing"
	kindStalled = "stalled"
	kindOrphan  = "orphan"
)

type torrentSnap struct {
	Hash      string
	Name      string
	State     string
	Complete  bool
	DownRate  int64
	Directory string
	ClientID  string
	Label     string
}

type finding struct {
	Kind      string
	Hash      string
	Name      string
	ClientID  string
	Directory string
	Label     string
	Suggested []string
}

// classifyTorrent returns health findings for one torrent.
// missingKnown is true when directory was checked and does not exist / list failed.
// stalledSince is the first time this hash looked stalled (zero = not tracked yet).
// now and stalledSec drive stalled duration.
func classifyTorrent(t torrentSnap, missingKnown bool, stalledSince time.Time, now time.Time, stalledSec int) []finding {
	var out []finding
	state := strings.ToLower(strings.TrimSpace(t.State))
	clientID := strings.TrimSpace(t.ClientID)
	if clientID == "" {
		clientID = "local-rtorrent"
	}

	base := finding{
		Hash: t.Hash, Name: t.Name, ClientID: clientID, Directory: t.Directory, Label: t.Label,
	}
	if state == "error" {
		f := base
		f.Kind = kindError
		f.Suggested = suggestedFor(kindError, clientID)
		out = append(out, f)
	}
	if strings.TrimSpace(t.Directory) != "" && missingKnown {
		f := base
		f.Kind = kindMissing
		f.Suggested = suggestedFor(kindMissing, clientID)
		out = append(out, f)
	}
	if looksStalled(t, state) {
		if stalledSec < 1 {
			stalledSec = 1800
		}
		if !stalledSince.IsZero() && now.Sub(stalledSince) >= time.Duration(stalledSec)*time.Second {
			f := base
			f.Kind = kindStalled
			f.Suggested = suggestedFor(kindStalled, clientID)
			out = append(out, f)
		}
	}
	return out
}

func looksStalled(t torrentSnap, state string) bool {
	if t.Complete {
		return false
	}
	if state == "hashing" || state == "closed" {
		return false
	}
	return t.DownRate == 0
}

func suggestedFor(kind, clientID string) []string {
	if !isPrimaryClient(clientID) {
		return nil
	}
	switch kind {
	case kindError, kindMissing:
		return []string{"hash", "pause", "erase"}
	case kindStalled:
		return []string{"hash", "pause"}
	default:
		return nil
	}
}

func isPrimaryClient(clientID string) bool {
	id := strings.TrimSpace(clientID)
	return id == "" || id == "local-rtorrent"
}

// isOrphanPath reports whether path is under a root but not covered by any torrent directory.
func isOrphanPath(path string, roots []string, torrentDirs []string) bool {
	path = filepath.Clean(strings.TrimSpace(path))
	if path == "" || path == "." {
		return false
	}
	underRoot := false
	for _, root := range roots {
		root = filepath.Clean(strings.TrimSpace(root))
		if root == "" {
			continue
		}
		if path == root {
			return false
		}
		if strings.HasPrefix(path, root+string(filepath.Separator)) {
			underRoot = true
			break
		}
	}
	if !underRoot {
		return false
	}
	for _, dir := range torrentDirs {
		dir = filepath.Clean(strings.TrimSpace(dir))
		if dir == "" {
			continue
		}
		if path == dir || strings.HasPrefix(dir, path+string(filepath.Separator)) || strings.HasPrefix(path, dir+string(filepath.Separator)) {
			return false
		}
	}
	return true
}
