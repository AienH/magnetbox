package stream

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// hasTrailingMoov returns true for MP4/MOV files whose 'moov' atom comes after
// the 'mdat' atom. Browsers cannot stream such files efficiently — they must
// read the full mdat before learning the index, which causes indefinite
// buffering on slow or mobile connections.
func hasTrailingMoov(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	for {
		var size uint32
		if err := binary.Read(f, binary.BigEndian, &size); err != nil {
			return false
		}
		var typ [4]byte
		if _, err := io.ReadFull(f, typ[:]); err != nil {
			return false
		}
		switch string(typ[:]) {
		case "moov":
			return false // moov before mdat — OK
		case "mdat":
			return true // mdat before moov — browser will stall
		}
		if size < 8 {
			return false // malformed
		}
		if _, err := f.Seek(int64(size-8), io.SeekCurrent); err != nil {
			return false
		}
	}
}

// Playback modes.
const (
	ModeDirect      = "direct"      // the browser decodes the file itself via the raw range endpoint
	ModeHLS         = "hls"         // ffmpeg remuxes (and only transcodes what is unavoidable) into HLS
	ModeUnsupported = "unsupported" // would need video transcoding, which is disabled
)

// Decision explains how a file will be played and why.
type Decision struct {
	Mode           string `json:"mode"`
	Reason         string `json:"reason,omitempty"`
	AudioTranscode bool   `json:"audioTranscode"`
	VideoTranscode bool   `json:"videoTranscode"`
}

// Containers and codecs a stock Chromium/WebKit browser decodes natively.
var directContainers = map[string]bool{
	"mp4": true, "m4v": true, "mov": true, "webm": true,
	"mp3": true, "m4a": true, "ogg": true, "opus": true, "wav": true, "flac": true, "aac": true,
}

var browserAudio = map[string]bool{"aac": true, "mp3": true, "opus": true, "vorbis": true, "flac": true}

// Codecs that can be stream-copied into fragmented MP4 without re-encoding.
var mp4CopyVideo = map[string]bool{"h264": true, "hevc": true, "vp9": true, "av1": true}

var mp4CopyAudio = map[string]bool{"aac": true, "mp3": true, "opus": true, "flac": true}

// isTenBit detects high-bit-depth pixel formats (yuv420p10le, yuv420p12le, ...) which
// browsers cannot decode from H.264.
func isTenBit(s *Stream) bool {
	if s == nil {
		return false
	}
	pf := strings.ToLower(s.PixelFormat)
	return strings.Contains(pf, "p10") || strings.Contains(pf, "p12") || strings.Contains(pf, "p16") ||
		strings.Contains(strings.ToLower(s.Profile), "high 10") || strings.Contains(strings.ToLower(s.Profile), "10bit")
}

// h264IsBrowserSafe applies the H.264 constraints Chromium enforces: 8-bit, profile <= High.
func h264IsBrowserSafe(s *Stream) bool {
	if s == nil || isTenBit(s) {
		return false
	}
	profile := strings.ToLower(s.Profile)
	return strings.HasPrefix(profile, "constrained") || strings.HasPrefix(profile, "baseline") ||
		strings.HasPrefix(profile, "main") || strings.HasPrefix(profile, "high")
}

// highBitrateThreshold is the overall file bitrate (bits/s) above which we force a
// transcode even for otherwise browser-compatible codecs. Files above this level
// commonly cause frame drops on mobile hardware decoders.
const highBitrateThreshold = 12_000_000 // 12 Mbps

// Decide chooses the playback mode for a file. ext is the file extension without the dot.
func Decide(ext string, mi *MediaInfo, allowHEVC, allowTranscode bool) Decision {
	ext = strings.ToLower(strings.TrimPrefix(ext, "."))
	if mi == nil {
		return Decision{Mode: ModeUnsupported, Reason: "无法读取媒体信息"}
	}
	v, a := mi.Video, mi.Audio

	needsVideoTranscode := false
	reason := ""
	switch {
	case v == nil: // audio only
	case v.CodecName == "h264" && !h264IsBrowserSafe(v):
		needsVideoTranscode = true
		reason = fmt.Sprintf("H.264 %s 位深/Profile 浏览器不支持", v.Profile)
	case v.CodecName == "hevc" && !allowHEVC:
		needsVideoTranscode = true
		reason = "HEVC 转码已关闭（MB_STREAM_HEVC）"
	case v.CodecName == "hevc" && isTenBit(v):
		// 10-bit HEVC cannot be decoded by any browser, and real-time software
		// transcoding on an ARM board is too CPU-intensive to be safe. Always
		// return unsupported so the UI offers an external-player link instead.
		return Decision{Mode: ModeUnsupported, Reason: fmt.Sprintf("HEVC %s 10 位色深，浏览器不支持，请用本地播放器打开", v.Profile)}
	case !mp4CopyVideo[v.CodecName]:
		needsVideoTranscode = true
		reason = fmt.Sprintf("视频编码 %s 无法直接封装", strings.ToUpper(v.CodecName))
	}

	videoDirect := v == nil ||
		(v.CodecName == "h264" && h264IsBrowserSafe(v)) ||
		(v.CodecName == "hevc" && allowHEVC && !isTenBit(v)) ||
		v.CodecName == "vp8" || v.CodecName == "vp9" || v.CodecName == "av1"
	audioDirect := a == nil || browserAudio[a.CodecName]

	if needsVideoTranscode {
		if !allowTranscode {
			return Decision{Mode: ModeUnsupported, Reason: reason + "，需要转码（已禁用 MB_ALLOW_TRANSCODE）"}
		}
		return Decision{
			Mode: ModeHLS, Reason: reason + "，实时转码中（CPU 占用高）",
			VideoTranscode: true, AudioTranscode: !audioDirect,
		}
	}

	// High-bitrate files need special handling even when the codec is browser-compatible.
	// At > 12 Mbps the browser must sustain that throughput continuously from the server;
	// any network hiccup causes a stall. We always remux these into HLS so the server can
	// buffer and pace the segments. If the codec also needs transcoding we re-encode, but
	// only when needsVideoTranscode is true — software-encoding 4K on ARM will crash the board.
	if v != nil && mi.BitRate > highBitrateThreshold {
		if needsVideoTranscode && allowTranscode {
			return Decision{
				Mode:           ModeHLS,
				Reason:         fmt.Sprintf("码率 %d Mbps 超过阈值且需要转码", mi.BitRate/1_000_000),
				VideoTranscode: true,
				AudioTranscode: !audioDirect,
			}
		}
		// Browser-safe codec at high bitrate: remux into HLS (stream-copy, no re-encode).
		return Decision{
			Mode:   ModeHLS,
			Reason: fmt.Sprintf("码率 %d Mbps 超过阈值，转封装为 HLS 以减少卡顿", mi.BitRate/1_000_000),
		}
	}

	if directContainers[ext] && videoDirect && audioDirect {
		// An MP4 whose 'moov' index sits at the end of the file cannot be
		// streamed by browsers without buffering the entire 'mdat' first.
		// Route it through the ffmpeg remux path instead.
		if mi.TrailingMoov {
			return Decision{Mode: ModeHLS, Reason: "MP4 索引在文件末尾，转封装为 fMP4/HLS 以支持流式播放"}
		}
		return Decision{Mode: ModeDirect}
	}
	d := Decision{Mode: ModeHLS, AudioTranscode: a != nil && !mp4CopyAudio[a.CodecName]}
	switch {
	case !directContainers[ext]:
		d.Reason = fmt.Sprintf("%s 容器浏览器不支持，转封装为 fMP4/HLS", strings.ToUpper(ext))
	case !videoDirect:
		d.Reason = "视频编码浏览器不支持"
	case !audioDirect:
		d.Reason = "音频编码浏览器不支持"
	}
	return d
}

// ExtOf returns the lower-case extension of a path without the dot.
func ExtOf(path string) string { return strings.ToLower(strings.TrimPrefix(filepath.Ext(path), ".")) }

// IsMediaFile reports whether the extension is worth probing at all.
func IsMediaFile(path string) bool {
	switch ExtOf(path) {
	case "mp4", "m4v", "mov", "webm", "mkv", "avi", "wmv", "flv", "ts", "m2ts", "mpg", "mpeg",
		"rmvb", "rm", "3gp", "ogv", "ogm", "mp3", "m4a", "aac", "ogg", "opus", "wav", "flac", "wma":
		return true
	}
	return false
}
