package engine

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/anacrolix/torrent"

	"magnetbox/internal/apperr"
)

// HTTPFilePath returns the absolute path of the file an HTTP task writes, or "" when
// the target has not been determined yet.
func (m *Manager) HTTPFilePath(id string) (string, error) {
	t, err := m.Get(id)
	if err != nil {
		return "", err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.Kind != KindHTTP {
		return "", apperr.BadRequest("not_http", "该任务不是 HTTP 直链任务")
	}
	if meta := decodeHTTPMeta(t.Meta); meta.FilePath != "" {
		return meta.FilePath, nil
	}
	if t.Name != "" {
		return filepath.Join(t.SavePath, t.Name), nil
	}
	return "", nil
}

// StreamableFile describes what a task can hand to the stream layer for one file.
type StreamableFile struct {
	Name      string
	Size      int64
	Completed bool
	Path      string // HTTP tasks: absolute path on disk
	Kind      string
}

// Streamable returns the streamable descriptor of a task file. For HTTP tasks only
// file index 0 exists and is only readable once the download has completed.
func (m *Manager) Streamable(id string, fileIndex int) (StreamableFile, error) {
	t, err := m.Get(id)
	if err != nil {
		return StreamableFile{}, err
	}
	snap := t.Snapshot(true)
	if snap.Kind == KindHTTP {
		if fileIndex != 0 {
			return StreamableFile{}, apperr.NotFound("file_not_found", "文件不存在")
		}
		path, err := m.HTTPFilePath(id)
		if err != nil || path == "" || snap.Name == "" {
			return StreamableFile{}, apperr.BadRequest("not_ready", "文件尚未创建")
		}
		return StreamableFile{
			Name: snap.Name, Size: snap.TotalSize, Completed: snap.Status == StatusCompleted,
			Path: path, Kind: KindHTTP,
		}, nil
	}
	for _, f := range snap.Files {
		if f.Index == fileIndex {
			return StreamableFile{
				Name: filepath.Base(strings.ReplaceAll(f.Path, "\\", "/")), Size: f.Size,
				Completed: f.Completed >= f.Size, Kind: KindBT,
			}, nil
		}
	}
	return StreamableFile{}, apperr.NotFound("file_not_found", "文件不存在")
}

// FocusPlayback raises the priority of the file currently being watched: its pieces are
// requested at PiecePriorityNow while every other selected file stays at Normal. This
// keeps the viewer smooth while the rest of the pack trickles in the background.
// The boost is intentionally not persisted: re-applying the user's file selection
// (e.g. after a change) restores the normal priorities.
func (m *Manager) FocusPlayback(id string, fileIndex int) error {
	t, err := m.Get(id)
	if err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.tor == nil || !t.HasMetadata || fileIndex < 0 || fileIndex >= len(t.Files) {
		return nil
	}
	tor := t.tor
	files := tor.Files()
	for i := range t.Files {
		torIndex := t.Files[i].torIndex
		if torIndex >= len(files) {
			continue
		}
		prio := torrent.PiecePriorityNone
		if t.isItemSelectedLocked(t.Files[i].Index) {
			prio = torrent.PiecePriorityNormal
			if t.Files[i].Index == fileIndex {
				prio = torrent.PiecePriorityNow
			}
		}
		files[torIndex].SetPriority(prio)
	}
	return nil
}

// OpenCompletedHTTP opens the finished file of an HTTP task for range serving.
func (m *Manager) OpenCompletedHTTP(id string) (*os.File, string, error) {
	sf, err := m.Streamable(id, 0)
	if err != nil {
		return nil, "", err
	}
	if sf.Kind != KindHTTP || !sf.Completed {
		return nil, "", apperr.BadRequest("not_ready", "HTTP 直链任务下载完成后才能播放")
	}
	f, err := os.Open(sf.Path)
	if err != nil {
		return nil, "", apperr.Internal("open_failed", "打开文件失败").WithCause(err)
	}
	return f, sf.Name, nil
}
