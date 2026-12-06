package stream

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Stream describes one audio or video stream as reported by ffprobe.
type Stream struct {
	Index       int    `json:"index"`
	CodecName   string `json:"codecName"`
	CodecType   string `json:"codecType"`
	Profile     string `json:"profile,omitempty"`
	PixelFormat string `json:"pixelFormat,omitempty"`
	Width       int    `json:"width,omitempty"`
	Height      int    `json:"height,omitempty"`
	Channels    int    `json:"channels,omitempty"`
	BitRate     int64  `json:"bitRate,omitempty"`
	Level       int    `json:"level,omitempty"`
	Default     bool   `json:"default"`
}

// MediaInfo is the subset of ffprobe output the stream layer reasons about.
type MediaInfo struct {
	Container    string  `json:"container"`
	Duration     float64 `json:"duration"`
	Size         int64   `json:"size"`
	BitRate      int64   `json:"bitRate"`
	Video        *Stream `json:"video,omitempty"`
	Audio        *Stream `json:"audio,omitempty"`
	AudioIndex   int     `json:"audioIndex"` // ordinal among audio streams for -map 0:a:N, -1 when absent
	TrailingMoov bool    `json:"trailingMoov,omitempty"` // MP4 index sits at EOF: browsers stall
}

type probeStream struct {
	Index       int    `json:"index"`
	CodecName   string `json:"codec_name"`
	CodecType   string `json:"codec_type"`
	Profile     string `json:"profile"`
	PixFmt      string `json:"pix_fmt"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	Channels    int    `json:"channels"`
	Level       int    `json:"level"`
	Disposition struct {
		Default int `json:"default"`
	} `json:"disposition"`
	Tags map[string]string `json:"tags"`
}

type probeFormat struct {
	FormatName string `json:"format_name"`
	Duration   string `json:"duration"`
	Size       string `json:"size"`
	BitRate    string `json:"bit_rate"`
}

type probeOutput struct {
	Format  probeFormat   `json:"format"`
	Streams []probeStream `json:"streams"`
}

// IsVideo reports whether the file has a video stream.
func (mi *MediaInfo) IsVideo() bool { return mi != nil && mi.Video != nil }

// parseProbe converts ffprobe JSON into MediaInfo.
func parseProbe(data []byte, fallbackSize int64) (*MediaInfo, error) {
	var out probeOutput
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("parsing ffprobe output: %w", err)
	}
	mi := &MediaInfo{Container: out.Format.FormatName, Size: fallbackSize, AudioIndex: -1}
	mi.Duration, _ = strconv.ParseFloat(strings.TrimSpace(out.Format.Duration), 64)
	if s := strings.TrimSpace(out.Format.Size); s != "" {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			mi.Size = n
		}
	}
	if s := strings.TrimSpace(out.Format.BitRate); s != "" {
		mi.BitRate, _ = strconv.ParseInt(s, 10, 64)
	}
	if idx := strings.IndexAny(mi.Container, ","); idx >= 0 {
		mi.Container = mi.Container[:idx]
	}
	audioOrdinal := 0
	for i := range out.Streams {
		ps := out.Streams[i]
		stream := Stream{
			Index: ps.Index, CodecName: ps.CodecName, CodecType: ps.CodecType, Profile: ps.Profile,
			PixelFormat: ps.PixFmt, Width: ps.Width, Height: ps.Height, Channels: ps.Channels, Level: ps.Level,
			Default: ps.Disposition.Default == 1,
		}
		if br := strings.TrimSpace(ps.Tags["bit_rate"]); br != "" {
			stream.BitRate, _ = strconv.ParseInt(br, 10, 64)
		}
		switch ps.CodecType {
		case "video":
			// Album art shows up as a zero-size (or attached_pic) video stream and is skipped.
			if mi.Video == nil && stream.Width > 0 && stream.Height > 0 && !strings.Contains(ps.Profile, "Still") {
				cp := stream
				mi.Video = &cp
			}
		case "audio":
			if mi.Audio == nil || (stream.Default && !mi.Audio.Default) {
				cp := stream
				mi.Audio = &cp
				mi.AudioIndex = audioOrdinal
			}
			audioOrdinal++
		}
	}
	return mi, nil
}

// probeFile runs ffprobe against the loopback raw endpoint for a torrent file.
func (s *Service) probeFile(ctx context.Context, taskID string, fileIndex int, size int64) (*MediaInfo, error) {
	token := s.issueToken(15 * time.Minute)
	defer s.revokeToken(token)
	args := []string{
		"-v", "error", "-print_format", "json", "-show_format", "-show_streams",
		"-headers", tokenHeader(token),
		"-user_agent", "magnetbox-probe",
		s.rawURL(taskID, fileIndex),
	}
	cmd := exec.CommandContext(ctx, s.cfg.FfprobePath, args...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("探测超时：所需分片尚未下载到位，请稍后重试")
		}
		return nil, fmt.Errorf("ffprobe failed: %v: %s", err, lastLines(stderr.String(), 6))
	}
	mi, err := parseProbe([]byte(stdout.String()), size)
	if err != nil {
		return nil, err
	}
	if mi.Video == nil && mi.Audio == nil {
		return nil, fmt.Errorf("no decodable streams found")
	}
	return mi, nil
}

func tokenHeader(token string) string { return "X-MB-Token: " + token + "\r\n" }

// probeFilePath runs ffprobe directly on a local file path (no loopback HTTP needed).
func (s *Service) probeFilePath(ctx context.Context, absPath string) (*MediaInfo, error) {
	info, err := os.Stat(absPath)
	if err != nil {
		return nil, fmt.Errorf("无法访问文件: %w", err)
	}
	size := info.Size()
	args := []string{
		"-v", "error", "-print_format", "json", "-show_format", "-show_streams",
		"-user_agent", "magnetbox-probe",
		absPath,
	}
	cmd := exec.CommandContext(ctx, s.cfg.FfprobePath, args...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("探测超时")
		}
		return nil, fmt.Errorf("ffprobe failed: %v: %s", err, lastLines(stderr.String(), 6))
	}
	mi, err := parseProbe([]byte(stdout.String()), size)
	if err != nil {
		return nil, err
	}
	if mi.Video == nil && mi.Audio == nil {
		return nil, fmt.Errorf("no decodable streams found")
	}
	// MP4/MOV with the index (moov) at EOF cannot be streamed by browsers;
	// note it so playback is forced through the ffmpeg remux path instead.
	if mi.Container == "mp4" || mi.Container == "mov" {
		mi.TrailingMoov = hasTrailingMoov(absPath)
	}
	return mi, nil
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	return strings.Join(lines, " | ")
}
