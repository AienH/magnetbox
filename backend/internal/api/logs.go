package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	logTailBytes    = 512 << 10 // read at most the last 512 KiB of the log file
	logDefaultLines = 400
	logMinLines     = 50
	logMaxLines     = 2000
	logMaxMessage   = 4000
	logMaxRaw       = 8192
)

type logLine struct {
	Time    string `json:"time,omitempty"`
	Level   string `json:"level,omitempty"`
	Message string `json:"message"`
	Raw     string `json:"raw"`
}

type logsResponse struct {
	Source    string    `json:"source"`
	Available bool      `json:"available"`
	Reason    string    `json:"reason,omitempty"`
	Path      string    `json:"path,omitempty"`
	Lines     []logLine `json:"lines"`
	Truncated bool      `json:"truncated"`
}

var (
	// scheme://user:pass@host -> scheme://***@host
	logURLCredentials = regexp.MustCompile(`(?i)([a-z][a-z0-9+.\-]*://)[^/@\s"\\]+@`)
	// JSON fields that carry accounts, passwords, keys, tokens or sessions.
	// Only these values are replaced; hosts, paths, status codes, durations and
	// request ids are kept so log lines stay useful for troubleshooting.
	logJSONSecret = regexp.MustCompile(`(?i)("(?:authorization|proxy-authorization|set-cookie|cookie|username|user|account|email|login|password|passwd|passphrase|token|access[_-]?token|refresh[_-]?token|id[_-]?token|secret|client[_-]?secret|api[_-]?key|apikey|access[_-]?key|private[_-]?key|session[_-]?id|sessionid|session|csrf|xsrf|credential|credentials)"\s*:\s*")[^"]*"`)
	// key=value / key: value forms in text logs; key and separator are kept.
	logKVSecret = regexp.MustCompile(`(?i)\b(authorization|proxy-authorization|set-cookie|cookie|username|user|account|email|login|password|passwd|passphrase|token|access[_-]?token|refresh[_-]?token|id[_-]?token|secret|client[_-]?secret|api[_-]?key|apikey|access[_-]?key|private[_-]?key|session[_-]?id|sessionid|session|csrf|xsrf|credential|credentials)(\s*[=:]\s*)("[^"]*"|'[^']*'|[^\s,;&}]+)`)
	// Bearer/Basic credentials copied from HTTP headers into log messages.
	logHTTPAuth = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{6,}`)
)

// handleSystemLogs returns a bounded tail of the application log. It never
// accepts a path: the source is always cfg.LogFile. Credentials (accounts,
// passwords, keys, tokens, cookies and sessions) are masked before the lines
// leave the process; all other diagnostic content is preserved.
func (s *Server) handleSystemLogs(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	limit := parseIntDefault(q.Get("limit"), logDefaultLines)
	limit = clamp(limit, logMinLines, logMaxLines)
	level := strings.ToUpper(strings.TrimSpace(q.Get("level")))
	search := strings.ToLower(strings.TrimSpace(q.Get("q")))

	resp := logsResponse{Source: "app", Path: s.cfg.LogFile, Lines: []logLine{}}
	if strings.TrimSpace(s.cfg.LogFile) == "" {
		resp.Reason = "未配置 MB_LOG_FILE，无法读取日志文件。请在部署配置中设置 MB_LOG_FILE 后重启服务。"
		writeJSON(w, http.StatusOK, resp)
		return
	}
	f, err := os.Open(s.cfg.LogFile)
	if err != nil {
		if os.IsNotExist(err) {
			resp.Reason = "日志文件尚不存在。服务写入第一条日志后即可查看。"
		} else {
			resp.Reason = "无法读取日志文件：" + err.Error()
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}
	defer func() { _ = f.Close() }()

	st, err := f.Stat()
	if err != nil {
		resp.Reason = "无法读取日志文件状态：" + err.Error()
		writeJSON(w, http.StatusOK, resp)
		return
	}
	start := int64(0)
	if st.Size() > logTailBytes {
		start = st.Size() - logTailBytes
		resp.Truncated = true
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		resp.Reason = "无法定位日志文件：" + err.Error()
		writeJSON(w, http.StatusOK, resp)
		return
	}
	data, err := io.ReadAll(io.LimitReader(f, logTailBytes))
	if err != nil {
		resp.Reason = "读取日志文件失败：" + err.Error()
		writeJSON(w, http.StatusOK, resp)
		return
	}
	// Drop the first, possibly partial, line when we started mid-file.
	if start > 0 {
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			data = data[i+1:]
		}
	}

	var lines []logLine
	for _, raw := range strings.Split(string(data), "\n") {
		raw = strings.TrimSuffix(raw, "\r")
		if raw == "" {
			continue
		}
		raw = redactLogLine(raw)
		line := parseLogLine(raw)
		if level != "" && level != "ALL" && !levelMatches(line.Level, level) {
			continue
		}
		if search != "" && !strings.Contains(strings.ToLower(line.Raw), search) {
			continue
		}
		lines = append(lines, line)
	}
	if len(lines) > limit {
		lines = lines[len(lines)-limit:]
		resp.Truncated = true
	}
	if lines == nil {
		lines = []logLine{}
	}
	resp.Available = true
	resp.Lines = lines
	writeJSON(w, http.StatusOK, resp)
}

func parseIntDefault(raw string, fallback int) int {
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return n
}

func clamp(v, min, max int) int {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

func levelMatches(lineLevel, wanted string) bool {
	if lineLevel == wanted {
		return true
	}
	return wanted == "WARN" && lineLevel == "WARNING"
}

func parseLogLine(raw string) logLine {
	line := logLine{Raw: truncateText(raw, logMaxRaw), Message: truncateText(raw, logMaxMessage)}
	var fields map[string]any
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		line.Level = sniffTextLevel(raw)
		return line
	}
	if v, ok := fields["time"].(string); ok {
		line.Time = v
	}
	if v, ok := fields["level"].(string); ok {
		line.Level = strings.ToUpper(v)
	}
	msg, _ := fields["msg"].(string)
	var keys []string
	for k := range fields {
		if k != "time" && k != "level" && k != "msg" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(msg)
	for _, k := range keys {
		b.WriteString(" ")
		b.WriteString(k)
		b.WriteString("=")
		b.WriteString(fmt.Sprint(fields[k]))
	}
	if text := strings.TrimSpace(b.String()); text != "" {
		line.Message = truncateText(text, logMaxMessage)
	}
	if line.Level == "" {
		line.Level = sniffTextLevel(raw)
	}
	return line
}

func sniffTextLevel(raw string) string {
	upper := strings.ToUpper(raw)
	for _, level := range []string{"ERROR", "WARN", "INFO", "DEBUG"} {
		if strings.Contains(upper, "LEVEL="+level) || strings.HasPrefix(upper, level+" ") {
			return level
		}
	}
	return ""
}

func truncateText(text string, max int) string {
	if len(text) <= max {
		return text
	}
	return text[:max] + "…"
}

func redactLogLine(line string) string {
	line = logJSONSecret.ReplaceAllString(line, `${1}***"`)
	line = logURLCredentials.ReplaceAllString(line, `${1}***@`)
	line = logHTTPAuth.ReplaceAllString(line, `${1} ***`)
	line = logKVSecret.ReplaceAllString(line, `${1}${2}***`)
	return line
}
