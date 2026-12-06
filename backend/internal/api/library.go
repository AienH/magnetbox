package api

import (
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"magnetbox/internal/engine"
)

// libraryItem describes one completed file discovered under the download directory.
// Playable files carry a task/file index pair so the frontend can reuse the existing
// player (including HTTP Range and HLS remux) without exposing arbitrary disk paths.
type libraryItem struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Path       string    `json:"path"` // path relative to the download directory
	Size       int64     `json:"size"`
	ModifiedAt time.Time `json:"modifiedAt"`
	Media      string    `json:"media"`
	TaskID     string    `json:"taskId,omitempty"`
	FileIndex  int       `json:"fileIndex,omitempty"`
	TaskName   string    `json:"taskName,omitempty"`
}

type libraryResponse struct {
	Items []libraryItem `json:"items"`
	Root  string        `json:"root"`
}

// handleLibrary lists files that are actually present on disk in the download directory.
// It deliberately scans the filesystem rather than the task table: users often keep
// finished files after removing a task, and those should still show up in the library.
func (s *Server) handleLibrary(w http.ResponseWriter, r *http.Request) {
	root := s.cfg.DownloadDir
	absRoot, err := filepath.Abs(root)
	if err != nil {
		s.respondError(w, r, err)
		return
	}

	// Build two lookups: files that are fully downloaded (playable, with a task ref)
	// and files that still belong to an active download (hidden until complete).
	type ref struct {
		taskID, taskName string
		fileIndex        int
	}
	doneByPath := make(map[string]ref)
	activePaths := make(map[string]bool)
	addPaths := func(paths []string, target func(string)) {
		for _, c := range paths {
			if abs, aerr := filepath.Abs(c); aerr == nil {
				target(abs)
			}
		}
	}
	for _, snap := range s.mg.List(true) {
		if snap.Kind == engine.KindHTTP {
			// HTTP downloads write directly to SavePath.
			if snap.TotalSize > 0 && snap.CompletedSize >= snap.TotalSize {
				addPaths([]string{snap.SavePath}, func(abs string) {
					doneByPath[abs] = ref{snap.ID, snap.Name, 0}
				})
			} else {
				addPaths([]string{snap.SavePath}, func(abs string) { activePaths[abs] = true })
			}
			continue
		}
		for _, f := range snap.Files {
			if !f.Selected || f.Size <= 0 {
				continue
			}
			// anacrolix writes single-file torrents directly under SavePath and
			// multi-file torrents under SavePath/<torrent name>/<file path>.
			paths := []string{
				filepath.Join(snap.SavePath, filepath.FromSlash(f.Path)),
				filepath.Join(snap.SavePath, snap.Name, filepath.FromSlash(f.Path)),
			}
			if f.Completed >= f.Size {
				addPaths(paths, func(abs string) { doneByPath[abs] = ref{snap.ID, snap.Name, f.Index} })
			} else {
				addPaths(paths, func(abs string) { activePaths[abs] = true })
			}
		}
	}

	items := make([]libraryItem, 0)
	seen := make(map[string]bool)
	err = filepath.WalkDir(absRoot, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil // tolerate unreadable subdirectories
		}
		if d.IsDir() {
			base := d.Name()
			if path != absRoot && (strings.HasPrefix(base, ".") || base == "hls") {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		// Ignore partial downloads and torrent metadata.
		if strings.HasSuffix(strings.ToLower(name), ".part") || strings.HasSuffix(strings.ToLower(name), ".torrent") ||
			strings.HasPrefix(name, ".") || strings.EqualFold(name, "thumbs.db") {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil || info.Size() <= 0 {
			return nil
		}
		abs, aerr := filepath.Abs(path)
		if aerr != nil {
			return nil
		}
		// A file still being written by a live task is not a finished resource.
		if activePaths[abs] {
			return nil
		}
		rel, rerr := filepath.Rel(absRoot, abs)
		if rerr != nil || strings.HasPrefix(rel, "..") {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if seen[rel] {
			return nil
		}
		seen[rel] = true
		item := libraryItem{
			ID:         rel,
			Name:       name,
			Path:       rel,
			Size:       info.Size(),
			ModifiedAt: info.ModTime(),
			Media:      engine.MediaKind(name),
		}
		if rf, ok := doneByPath[abs]; ok {
			item.TaskID = rf.taskID
			item.FileIndex = rf.fileIndex
			item.TaskName = rf.taskName
		}
		items = append(items, item)
		return nil
	})
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].ModifiedAt.After(items[j].ModifiedAt)
	})
	writeJSON(w, http.StatusOK, libraryResponse{Items: items, Root: absRoot})
}
