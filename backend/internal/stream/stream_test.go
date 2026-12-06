package stream

import (
	"net/http"
	"testing"
)

func TestDecide(t *testing.T) {
	h264 := &Stream{CodecName: "h264", Profile: "High", PixelFormat: "yuv420p"}
	aac := &Stream{CodecName: "aac"}
	cases := []struct {
		name             string
		ext              string
		mi               *MediaInfo
		allowHEVC        bool
		allowTranscode   bool
		wantMode         string
		wantAudioXcode   bool
		wantVideoXcode   bool
	}{
		{"mp4 h264/aac direct", "mp4", &MediaInfo{Video: h264, Audio: aac}, true, false, ModeDirect, false, false},
		{"mkv h264/aac remux", "mkv", &MediaInfo{Video: h264, Audio: aac}, true, false, ModeHLS, false, false},
		{"mkv h264/ac3 remux + audio transcode", "mkv", &MediaInfo{Video: h264, Audio: &Stream{CodecName: "ac3"}}, true, false, ModeHLS, true, false},
		{"mp4 hevc when hevc disabled needs transcode", "mp4", &MediaInfo{Video: &Stream{CodecName: "hevc"}, Audio: aac}, false, false, ModeUnsupported, false, false},
		{"mp4 hevc when hevc enabled direct", "mp4", &MediaInfo{Video: &Stream{CodecName: "hevc"}, Audio: aac}, true, false, ModeDirect, false, false},
		{"h264 10bit unsupported", "mkv", &MediaInfo{Video: &Stream{CodecName: "h264", Profile: "High 10", PixelFormat: "yuv420p10le"}, Audio: aac}, true, false, ModeUnsupported, false, false},
		{"mpeg2 with transcode enabled", "mpg", &MediaInfo{Video: &Stream{CodecName: "mpeg2video"}, Audio: &Stream{CodecName: "mp3"}}, true, true, ModeHLS, false, true},
		{"audio only mp3 direct", "mp3", &MediaInfo{Audio: &Stream{CodecName: "mp3"}}, true, false, ModeDirect, false, false},
		{"no info", "mkv", nil, true, false, ModeUnsupported, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Decide(c.ext, c.mi, c.allowHEVC, c.allowTranscode)
			if got.Mode != c.wantMode || got.AudioTranscode != c.wantAudioXcode || got.VideoTranscode != c.wantVideoXcode {
				t.Fatalf("Decide() = %+v, want mode=%s audio=%v video=%v", got, c.wantMode, c.wantAudioXcode, c.wantVideoXcode)
			}
		})
	}
}

func TestParseProbe(t *testing.T) {
	raw := `{"format":{"format_name":"matroska,webm","duration":"596.5","size":"1000","bit_rate":"2000"},
	  "streams":[
	    {"index":0,"codec_name":"h264","codec_type":"video","profile":"High","pix_fmt":"yuv420p","width":1920,"height":1080},
	    {"index":1,"codec_name":"aac","codec_type":"audio","channels":2},
	    {"index":2,"codec_name":"mjpeg","codec_type":"video","width":320,"height":180,"disposition":{"attached_pic":1}}
	  ]}`
	mi, err := parseProbe([]byte(raw), 42)
	if err != nil {
		t.Fatal(err)
	}
	if mi.Container != "matroska" || mi.Duration != 596.5 || mi.Size != 1000 || mi.BitRate != 2000 {
		t.Fatalf("unexpected media info: %+v", mi)
	}
	if mi.Video == nil || mi.Video.CodecName != "h264" || mi.Video.Width != 1920 {
		t.Fatalf("video stream not parsed: %+v", mi.Video)
	}
	if mi.Audio == nil || mi.Audio.CodecName != "aac" || mi.AudioIndex != 0 {
		t.Fatalf("audio stream not parsed: %+v", mi.Audio)
	}
}

func TestParseRangeHeader(t *testing.T) {
	cases := []struct {
		spec       string
		size       int64
		start      int64
		length     int64
		status     int
		wantErr    bool
	}{
		{"", 1000, 0, 1000, http.StatusOK, false},
		{"bytes=0-", 1000, 0, 1000, http.StatusPartialContent, false},
		{"bytes=100-199", 1000, 100, 100, http.StatusPartialContent, false},
		{"bytes=900-", 1000, 900, 100, http.StatusPartialContent, false},
		{"bytes=-100", 1000, 900, 100, http.StatusPartialContent, false},
		{"bytes=900-5000", 1000, 900, 100, http.StatusPartialContent, false},
		{"bytes=1000-", 1000, 0, 0, 0, true},
		{"bytes=abc", 1000, 0, 1000, http.StatusOK, false},
		{"bytes=0-99,200-299", 1000, 0, 100, http.StatusPartialContent, false},
	}
	for _, c := range cases {
		start, length, status, err := parseRangeHeader(c.spec, c.size)
		if (err != nil) != c.wantErr {
			t.Fatalf("parseRangeHeader(%q) err=%v wantErr=%v", c.spec, err, c.wantErr)
		}
		if err != nil {
			continue
		}
		if start != c.start || length != c.length || status != c.status {
			t.Errorf("parseRangeHeader(%q) = (%d,%d,%d), want (%d,%d,%d)", c.spec, start, length, status, c.start, c.length, c.status)
		}
	}
}
