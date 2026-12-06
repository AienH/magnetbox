package engine

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/storage"
)

// Status is the lifecycle state of a task.
type Status string

const (
	StatusResolving   Status = "resolving"
	StatusDownloading Status = "downloading"
	StatusPaused      Status = "paused"
	StatusSeeding     Status = "seeding"
	StatusCompleted   Status = "completed"
	StatusFailed      Status = "failed"
)

// Task kinds.
const (
	KindBT   = "bt"
	KindHTTP = "http"
)

// Media kinds reported per file so the UI knows what can be played.
const (
	MediaNone  = ""
	MediaVideo = "video"
	MediaAudio = "audio"
)

var videoExts = map[string]bool{
	"mp4": true, "mkv": true, "webm": true, "avi": true, "mov": true, "m4v": true, "wmv": true,
	"flv": true, "ts": true, "m2ts": true, "mpg": true, "mpeg": true, "rmvb": true, "rm": true,
	"3gp": true, "ogv": true, "ogm": true, "iso": false,
}

var audioExts = map[string]bool{
	"mp3": true, "flac": true, "m4a": true, "aac": true, "ogg": true, "opus": true, "wav": true, "wma": true,
}

// FileInfo describes one file inside a task.
type FileInfo struct {
	Index     int    `json:"index"`
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	Completed int64  `json:"completed"`
	Selected  bool   `json:"selected"`
	Media     string `json:"media"`
	// torIndex is the position in torrent.Files() (padding files are skipped in the display list).
	torIndex int
}

// Snapshot is the lightweight, JSON-friendly view of a task that is pushed over the
// WebSocket every second and returned by the list endpoint.
type Snapshot struct {
	ID              string    `json:"id"`
	Kind            string    `json:"kind"`
	Name            string    `json:"name"`
	Status          Status    `json:"status"`
	Progress        float64   `json:"progress"`
	TotalSize       int64     `json:"totalSize"`
	CompletedSize   int64     `json:"completedSize"`
	DownloadedBytes int64     `json:"downloadedBytes"`
	UploadedBytes   int64     `json:"uploadedBytes"`
	DownSpeed       float64   `json:"downSpeed"`
	UpSpeed         float64   `json:"upSpeed"`
	ETA             int64     `json:"eta"`
	Ratio           float64   `json:"ratio"`
	RatioLimit      float64   `json:"ratioLimit"`
	Peers           int       `json:"peers"`
	Seeds           int       `json:"seeds"`
	HasMetadata     bool      `json:"hasMetadata"`
	FileCount       int       `json:"fileCount"`
	VideoFiles      []int     `json:"videoFiles,omitempty"`
	URI             string    `json:"uri"`
	InfoHash        string    `json:"infoHash,omitempty"`
	SavePath        string    `json:"savePath"`
	Folder          string    `json:"folder"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
	Error           string    `json:"error,omitempty"`
	Files           []FileInfo `json:"files,omitempty"`
}

// Task is the in-memory state of one download. Every field is guarded by mu.
type Task struct {
	ID         string
	Kind       string
	URI        string
	SavePath   string
	Folder     string
	CreatedAt  time.Time
	UpdatedAt  time.Time
	RatioLimit float64

	mu          sync.Mutex
	Name        string
	Status      Status
	InfoHash    string
	Total       int64
	Completed   int64
	Downloaded  int64
	Uploaded    int64
	Error       string
	Meta        string
	Selected    string
	selectedSet map[int]bool // nil means every file is selected
	Files       []FileInfo
	HasMetadata bool
	isDir       bool // multi-file torrent: files live under SavePath/<Name>/

	// runtime handles
	tor         *torrent.Torrent
	http        *httpDownloader
	storageCloser storage.ClientImplCloser

	// sampling state
	baseDownloaded int64
	baseUploaded   int64
	lastCompleted  int64
	lastUploaded   int64
	lastSample     time.Time
	downSpeed      float64
	upSpeed        float64
	peers          int
	seeds          int
	dirty          bool
}

// Snapshot returns a point-in-time view of the task. When withFiles is true the file
// list and per-file progress are included.
func (t *Task) Snapshot(withFiles bool) Snapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := Snapshot{
		ID: t.ID, Kind: t.Kind, Name: t.Name, Status: t.Status,
		TotalSize: t.Total, CompletedSize: t.Completed,
		DownloadedBytes: t.Downloaded, UploadedBytes: t.Uploaded,
		DownSpeed: t.downSpeed, UpSpeed: t.upSpeed,
		RatioLimit: t.RatioLimit, Peers: t.peers, Seeds: t.seeds,
		HasMetadata: t.HasMetadata, FileCount: len(t.Files),
		URI: t.URI, InfoHash: t.InfoHash, SavePath: t.SavePath, Folder: t.Folder,
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt, Error: t.Error,
	}
	if t.Total > 0 {
		s.Progress = float64(t.Completed) / float64(t.Total)
		if s.Progress > 1 {
			s.Progress = 1
		}
	}
	if t.Downloaded > 0 {
		s.Ratio = float64(t.Uploaded) / float64(t.Downloaded)
	} else if t.Uploaded > 0 {
		s.Ratio = -1 // seeded without downloading: treat as "unbounded"
	}
	if t.Status == StatusDownloading && t.downSpeed > 0 && t.Total > t.Completed {
		s.ETA = int64(float64(t.Total-t.Completed) / t.downSpeed)
	} else {
		s.ETA = -1
	}
	if withFiles {
		files := make([]FileInfo, len(t.Files))
		copy(files, t.Files)
		for i := range files {
			files[i].Selected = t.isItemSelectedLocked(files[i].Index)
		}
		s.Files = files
	}
	for _, f := range t.Files {
		if f.Media == MediaVideo {
			s.VideoFiles = append(s.VideoFiles, f.Index)
		}
	}
	return s
}

func (t *Task) isItemSelectedLocked(index int) bool {
	if t.selectedSet == nil {
		return true
	}
	return t.selectedSet[index]
}

// MediaKind classifies a file name for playback.
func MediaKind(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	ext = strings.TrimPrefix(ext, ".")
	switch {
	case videoExts[ext]:
		return MediaVideo
	case audioExts[ext]:
		return MediaAudio
	}
	return MediaNone
}

// encodeSelection serialises a selection into the stored representation.
func encodeSelection(indices []int) string {
	if len(indices) == 0 {
		return "*"
	}
	b, _ := json.Marshal(indices)
	return string(b)
}

// decodeSelection parses the stored representation; nil means "every file".
func decodeSelection(s string) map[int]bool {
	s = strings.TrimSpace(s)
	if s == "" || s == "*" {
		return nil
	}
	var indices []int
	if err := json.Unmarshal([]byte(s), &indices); err != nil {
		return nil
	}
	set := make(map[int]bool, len(indices))
	for _, i := range indices {
		set[i] = true
	}
	return set
}
