package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

type archiveEntry struct {
	ID        string    `json:"id"`
	From      string    `json:"from"`
	StartedAt time.Time `json:"started_at"`
	Video     bool      `json:"video"`
	Frames    int       `json:"frames"`
}

type archiveStore struct {
	mu      sync.Mutex
	dir     string
	keep    int
	entries []archiveEntry
}

var archiveID = regexp.MustCompile(`^[0-9]{20}-[a-f0-9]{16}$`)

func openArchive(dir string, keep int) (*archiveStore, error) {
	if keep == 0 {
		keep = 50
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	a := &archiveStore{dir: dir, keep: keep, entries: []archiveEntry{}}
	items, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if !item.IsDir() || !archiveID.MatchString(item.Name()) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, item.Name(), "meta.json"))
		if err != nil {
			return nil, fmt.Errorf("read recording metadata: %w", err)
		}
		var entry archiveEntry
		if json.Unmarshal(b, &entry) != nil || entry.ID != item.Name() {
			return nil, fmt.Errorf("invalid recording metadata: %s", item.Name())
		}
		a.entries = append(a.entries, entry)
	}
	if err := a.prune(); err != nil {
		return nil, err
	}
	return a, nil
}

func (a *archiveStore) prune() error {
	sort.Slice(a.entries, func(i, j int) bool { return a.entries[i].ID > a.entries[j].ID })
	for len(a.entries) > a.keep {
		last := a.entries[len(a.entries)-1]
		if err := os.RemoveAll(filepath.Join(a.dir, last.ID)); err != nil {
			return err
		}
		a.entries = a.entries[:len(a.entries)-1]
	}
	return nil
}

func (a *archiveStore) save(c *call, clip recording) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	hash := sha256.Sum256([]byte(c.id))
	id := fmt.Sprintf("%020d-%x", c.when.UnixNano(), hash[:8])
	entry := archiveEntry{ID: id, From: c.from, StartedAt: c.when, Video: len(clip.mp4) > 0, Frames: clip.frames}
	dir, err := os.MkdirTemp(a.dir, ".pending-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if entry.Video {
		if err := os.WriteFile(filepath.Join(dir, "video.mp4"), clip.mp4, 0600); err != nil {
			return err
		}
	}
	b, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), b, 0600); err != nil {
		return err
	}
	if err := os.Rename(dir, filepath.Join(a.dir, id)); err != nil {
		return err
	}
	a.entries = append(a.entries, entry)
	return a.prune()
}

func (a *archiveStore) list() []archiveEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]archiveEntry{}, a.entries...)
}

func (a *archiveStore) serve(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/recordings/")
	if !archiveID.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	a.mu.Lock()
	var found bool
	for _, entry := range a.entries {
		if entry.ID == id && entry.Video {
			found = true
			break
		}
	}
	if !found {
		a.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(filepath.Join(a.dir, id, "video.mp4"))
	a.mu.Unlock()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.Error(w, "recording unavailable", 500)
		return
	}
	w.Header().Set("Content-Type", "video/mp4")
	http.ServeContent(w, r, id+".mp4", info.ModTime(), f)
}
