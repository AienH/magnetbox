package api

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"magnetbox/internal/apperr"
	"magnetbox/internal/store"
)

// smbRoot returns the configured local path that maps to the Samba share,
// or an error if MB_SMB_SHARE_DIR is not set.
func (s *Server) smbRoot() (string, error) {
	if s.cfg.SmbShareDir == "" {
		return "", apperr.BadRequest("smb_not_configured", "服务端未配置 Samba 共享目录（MB_SMB_SHARE_DIR）")
	}
	return s.cfg.SmbShareDir, nil
}

// safeSmbPath resolves a client-supplied relative path under the Samba share root.
func (s *Server) safeSmbPath(rel string) (string, error) {
	root, err := s.smbRoot()
	if err != nil {
		return "", err
	}
	if filepath.IsAbs(rel) {
		return "", apperr.BadRequest("invalid_path", "路径必须是相对路径")
	}
	clean := filepath.Clean(filepath.Join(root, filepath.FromSlash(rel)))
	r, err := filepath.Rel(root, clean)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(os.PathSeparator)) {
		return "", apperr.BadRequest("invalid_path", "路径越界")
	}
	return clean, nil
}

// mediaExtensions is the set of file extensions shown in the Samba browser.
var mediaExtensions = map[string]bool{
	".mp4": true, ".mkv": true, ".avi": true, ".mov": true, ".wmv": true,
	".m4v": true, ".ts": true, ".flv": true, ".webm": true, ".rmvb": true,
	".mp3": true, ".aac": true, ".flac": true, ".wav": true, ".m4a": true,
	".opus": true,
}

type smbEntry struct {
	Name       string    `json:"name"`
	IsDir      bool      `json:"isDir"`
	Size       int64     `json:"size"`
	ModifiedAt time.Time `json:"modifiedAt"`
}

type smbBrowseResponse struct {
	Path  string     `json:"path"`
	Items []smbEntry `json:"items"`
}

// handleSmbBrowse lists files in the Samba share directory at the given path.
// GET /api/smb/browse?path=relative/path
func (s *Server) handleSmbBrowse(w http.ResponseWriter, r *http.Request) {
	rel := r.URL.Query().Get("path")
	abs, err := s.safeSmbPath(rel)
	if err != nil {
		s.respondError(w, r, err)
		return
	}

	entries, err := os.ReadDir(abs)
	if err != nil {
		if os.IsNotExist(err) {
			s.respondError(w, r, apperr.NotFound("path_not_found", "目录不存在"))
		} else {
			s.respondError(w, r, err)
		}
		return
	}

	items := make([]smbEntry, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if e.IsDir() {
			items = append(items, smbEntry{Name: name, IsDir: true, ModifiedAt: info.ModTime()})
		} else {
			ext := strings.ToLower(filepath.Ext(name))
			if !mediaExtensions[ext] {
				continue
			}
			items = append(items, smbEntry{Name: name, Size: info.Size(), ModifiedAt: info.ModTime()})
		}
	}

	// Directories first, then files; both alphabetically.
	sort.Slice(items, func(i, j int) bool {
		if items[i].IsDir != items[j].IsDir {
			return items[i].IsDir
		}
		return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
	})

	// Relative path shown in the response (use "/" for root).
	displayPath := filepath.ToSlash(rel)
	if displayPath == "" || displayPath == "." {
		displayPath = "/"
	}
	writeJSON(w, http.StatusOK, smbBrowseResponse{Path: displayPath, Items: items})
}

// smbImportRequest is the JSON body for POST /api/smb/import.
type smbImportRequest struct {
	Files  []string `json:"files"`  // relative paths within the Samba share
	Folder string   `json:"folder"` // optional subfolder in the download directory
}

type smbImportResult struct {
	Imported []smbImportedFile `json:"imported"`
	Errors   []smbImportError  `json:"errors"`
}

type smbImportedFile struct {
	Src  string `json:"src"`
	Dst  string `json:"dst"`
	Size int64  `json:"size"`
}

type smbImportError struct {
	Src   string `json:"src"`
	Error string `json:"error"`
}

// handleSmbImport copies files from the Samba share into the download directory.
// Because both paths live on the same host filesystem the copy never traverses the
// network; it is limited only by disk I/O.
// POST /api/smb/import
func (s *Server) handleSmbImport(w http.ResponseWriter, r *http.Request) {
	defer drainAndClose(r)
	var req smbImportRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.respondError(w, r, err)
		return
	}
	if len(req.Files) == 0 {
		s.respondError(w, r, apperr.BadRequest("missing_files", "files 列表不能为空"))
		return
	}

	dstDir, err := s.safePath(req.Folder, true)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		s.respondError(w, r, err)
		return
	}

	result := smbImportResult{
		Imported: make([]smbImportedFile, 0),
		Errors:   make([]smbImportError, 0),
	}

	for _, relSrc := range req.Files {
		srcAbs, err := s.safeSmbPath(relSrc)
		if err != nil {
			result.Errors = append(result.Errors, smbImportError{Src: relSrc, Error: err.Error()})
			continue
		}

		info, err := os.Stat(srcAbs)
		if err != nil {
			result.Errors = append(result.Errors, smbImportError{Src: relSrc, Error: "源文件不存在"})
			continue
		}
		if info.IsDir() {
			result.Errors = append(result.Errors, smbImportError{Src: relSrc, Error: "不支持导入文件夹"})
			continue
		}

		fileName := filepath.Base(srcAbs)
		dstAbs := filepath.Join(dstDir, fileName)
		if _, err := os.Lstat(dstAbs); err == nil {
			result.Errors = append(result.Errors, smbImportError{Src: relSrc, Error: "同名文件已存在"})
			continue
		}

		copied, err := copyFile(srcAbs, dstAbs)
		if err != nil {
			result.Errors = append(result.Errors, smbImportError{Src: relSrc, Error: "复制失败: " + err.Error()})
			continue
		}

		dstRel, err := s.relPath(dstAbs)
		if err != nil {
			dstRel = filepath.ToSlash(filepath.Join(req.Folder, fileName))
		}

		if _, herr := s.st.InsertHistory(r.Context(), store.HistoryItem{
			Kind: "upload", URI: "", Name: dstRel, TotalSize: copied, FinishedAt: time.Now(),
		}); herr != nil {
			s.log.Warn("recording smb import history", "err", herr)
		}

		result.Imported = append(result.Imported, smbImportedFile{
			Src:  relSrc,
			Dst:  dstRel,
			Size: copied,
		})
	}

	writeJSON(w, http.StatusOK, result)
}

// copyFile copies src to dst atomically via a temp file, returning bytes written.
func copyFile(src, dst string) (int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()

	dir := filepath.Dir(dst)
	tmp, err := os.CreateTemp(dir, ".import-*.tmp")
	if err != nil {
		return 0, err
	}
	tmpName := tmp.Name()

	n, copyErr := io.Copy(tmp, in)
	closeErr := tmp.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(tmpName)
		if copyErr != nil {
			return 0, copyErr
		}
		return 0, closeErr
	}

	if err := os.Rename(tmpName, dst); err != nil {
		_ = os.Remove(tmpName)
		return 0, err
	}
	return n, nil
}
