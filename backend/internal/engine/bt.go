package engine

import (
	"strings"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/storage"

	"magnetbox/internal/store"
)

// startBT adds the torrent to the client and kicks off metadata resolution.
func (m *Manager) startBT(t *Task, spec *torrent.TorrentSpec, paused bool) {
	m.withStorage(spec, t.SavePath)
	tor, _, err := m.client.AddTorrentSpec(spec)
	if err != nil {
		m.failTask(t, err)
		return
	}
	t.mu.Lock()
	t.tor = tor
	t.storageCloser = spec.Storage.(storage.ClientImplCloser)
	if paused {
		t.Status = StatusPaused
	}
	if !spec.InfoHash.IsZero() {
		t.InfoHash = spec.InfoHash.HexString()
	}
	t.mu.Unlock()
	m.safego(t.ID, func() { m.resolveBT(t.ID, Status("")) })
}

// resolveBT waits for the torrent metadata, builds the file list, applies the
// selection and moves the task into the downloading state.
// storedStatus carries the pre-restart status when the task is being restored.
func (m *Manager) resolveBT(id string, storedStatus Status) {
	t := m.get(id)
	if t == nil {
		return
	}
	t.mu.Lock()
	tor := t.tor
	t.mu.Unlock()
	if tor == nil {
		return
	}
	select {
	case <-tor.GotInfo():
	case <-m.done:
		return
	}
	t = m.get(id)
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.tor == nil {
		return
	}
	info := t.tor.Info()
	if info == nil {
		return
	}
	t.HasMetadata = true
	t.isDir = info.IsDir()
	t.InfoHash = t.tor.InfoHash().HexString()
	mi := t.tor.Metainfo()
	m.saveTorrentFile(&mi)
	if name := info.BestName(); name != "" && name != "-" {
		t.Name = name
	}

	t.Files = t.Files[:0]
	files := t.tor.Files()
	displayIndex := 0
	for i, f := range files {
		fi := f.FileInfo()
		if strings.ContainsRune(fi.Attr, 'p') {
			continue // BEP 47 padding file: never shown or selected
		}
		path := f.DisplayPath()
		if path == "" {
			path = f.Path()
		}
		t.Files = append(t.Files, FileInfo{
			Index: displayIndex, Path: path, Size: f.Length(),
			Media: MediaKind(path), torIndex: i,
		})
		displayIndex++
	}
	if t.selectedSet != nil {
		valid := make(map[int]bool, len(t.selectedSet))
		for _, f := range t.Files {
			if t.selectedSet[f.Index] {
				valid[f.Index] = true
			}
		}
		if len(valid) == 0 {
			t.selectedSet = nil
			t.Selected = "*"
		} else {
			t.selectedSet = valid
		}
	}
	t.applyPrioritiesLocked()
	t.recomputeProgressLocked()

	switch {
	case storedStatus == StatusPaused || t.Status == StatusPaused:
		t.Status = StatusPaused
		t.tor.DisallowDataDownload()
		t.tor.DisallowDataUpload()
	case storedStatus == StatusFailed:
		t.Status = StatusFailed
		t.tor.DisallowDataDownload()
		t.tor.DisallowDataUpload()
	case storedStatus == StatusCompleted:
		t.Status = StatusCompleted
		t.tor.DisallowDataDownload()
		t.tor.DisallowDataUpload()
	case storedStatus == StatusSeeding:
		t.Status = StatusSeeding
		t.tor.AllowDataDownload()
		t.tor.AllowDataUpload()
	default:
		t.Status = StatusDownloading
		t.tor.AllowDataDownload()
		t.tor.AllowDataUpload()
	}
	if t.Completed >= t.Total && t.Total > 0 && t.Status == StatusDownloading {
		if t.shouldSeedLocked() {
			t.Status = StatusSeeding
		} else {
			t.Status = StatusCompleted
			t.tor.DisallowDataUpload()
		}
	}
	t.dirty = true

	row := t.toRow()
	stored := make([]store.File, 0, len(t.Files))
	for _, f := range t.Files {
		stored = append(stored, store.File{TaskID: t.ID, Index: f.Index, Path: f.Path, Size: f.Size})
	}
	m.persistRow(row, stored)
	m.log.Info("torrent metadata ready", "task", t.ID, "name", t.Name, "files", len(t.Files), "size", t.Total)
}

// applyPrioritiesLocked maps the file selection onto piece priorities.
func (t *Task) applyPrioritiesLocked() {
	if t.tor == nil {
		return
	}
	files := t.tor.Files()
	for i := range t.Files {
		torIndex := t.Files[i].torIndex
		if torIndex >= len(files) {
			continue
		}
		prio := torrent.PiecePriorityNone
		if t.isItemSelectedLocked(t.Files[i].Index) {
			prio = torrent.PiecePriorityNormal
		}
		files[torIndex].SetPriority(prio)
	}
}

// persistRow flushes the task row and its file list; the caller must not hold t.mu.
func (m *Manager) persistRow(row *store.Task, files []store.File) {
	ctx, cancel := contextWithTimeout(10 * time.Second)
	defer cancel()
	if len(files) > 0 {
		if err := m.st.ReplaceFiles(ctx, row.ID, files); err != nil {
			m.log.Warn("persisting files", "task", row.ID, "err", err)
		}
	}
	if err := m.st.SaveTask(ctx, row); err != nil {
		m.log.Warn("persisting task", "task", row.ID, "err", err)
	}
}
