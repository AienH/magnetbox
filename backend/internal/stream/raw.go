package stream

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// MaxServeRate caps how fast raw file bytes are pushed to a single client, in
// bytes per second. 100 MiB/s is well above what any video playback needs
// (~40 Mbit/s for 4K) but prevents a LAN client from saturating the board's
// memory bus and triggering a hardware watchdog reset. Set to 0 to disable.
var MaxServeRate int64 = 100 << 20

// pacingReader wraps a reader and limits throughput to rateBytes per second.
// It uses a simple leaky-bucket: sleep until the allotted bytes for the
// current second are available.
type pacingReader struct {
	rd        io.Reader
	rate      int64     // bytes per second (0 = unlimited)
	bucketAt  time.Time // start of current 1-second bucket
	bucketLeft int64    // bytes remaining in current bucket
}

func newPacingReader(rd io.Reader, rate int64) *pacingReader {
	return &pacingReader{rd: rd, rate: rate, bucketAt: time.Now(), bucketLeft: rate}
}

func (p *pacingReader) Read(buf []byte) (int, error) {
	if p.rate <= 0 {
		return p.rd.Read(buf)
	}
	now := time.Now()
	if now.Sub(p.bucketAt) >= time.Second {
		p.bucketAt = now
		p.bucketLeft = p.rate
	}
	if p.bucketLeft <= 0 {
		// sleep until the next bucket
		sleep := time.Second - time.Since(p.bucketAt)
		if sleep > 0 {
			time.Sleep(sleep)
		}
		p.bucketAt = time.Now()
		p.bucketLeft = p.rate
	}
	want := int64(len(buf))
	if want > p.bucketLeft {
		want = p.bucketLeft
	}
	n, err := p.rd.Read(buf[:want])
	p.bucketLeft -= int64(n)
	return n, err
}

var contentTypes = map[string]string{
	"mp4": "video/mp4", "m4v": "video/mp4", "mov": "video/quicktime", "webm": "video/webm",
	"mkv": "video/x-matroska", "ts": "video/mp2t", "m2ts": "video/mp2t", "avi": "video/x-msvideo",
	"mp3": "audio/mpeg", "m4a": "audio/mp4", "aac": "audio/aac", "ogg": "audio/ogg", "opus": "audio/ogg",
	"wav": "audio/wav", "flac": "audio/flac",
}

// ContentTypeFor maps a file name to a MIME type suitable for a media element.
func ContentTypeFor(name string) string {
	if ct, ok := contentTypes[ExtOf(name)]; ok {
		return ct
	}
	return "application/octet-stream"
}

// ServeRange writes up to `size` bytes from rd to the response, honouring a single
// HTTP Range request. Reads block until the torrent reader has the data, so the
// server must not impose a write timeout on this handler.
func ServeRange(w http.ResponseWriter, r *http.Request, rd io.ReadSeekCloser, size int64, contentType string) {
	defer rd.Close()
	h := w.Header()
	h.Set("Accept-Ranges", "bytes")
	h.Set("Content-Type", contentType)
	h.Set("Cache-Control", "no-store")

	start, length, status, err := parseRangeHeader(r.Header.Get("Range"), size)
	if err != nil {
		h.Set("Content-Range", fmt.Sprintf("bytes */%d", size))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	if status == http.StatusPartialContent {
		h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, start+length-1, size))
	}
	h.Set("Content-Length", strconv.FormatInt(length, 10))
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return
	}
	if _, err := rd.Seek(start, io.SeekStart); err != nil {
		return
	}
	// Wrap with pacing so a fast LAN client cannot pull the whole file in one
	// burst and saturate the board's I/O + memory bus (hard-reset on small RAM).
	pr := newPacingReader(struct{ io.Reader }{rd}, MaxServeRate)
	buf := make([]byte, 256<<10)
	rc := http.NewResponseController(w)
	remaining := length
	for remaining > 0 {
		want := int(min(int64(len(buf)), remaining))
		n, rerr := pr.Read(buf[:want])
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			_ = rc.Flush()
			remaining -= int64(n)
		}
		if rerr != nil {
			return // EOF, client disconnect or cancelled context: the status line is already sent
		}
	}
}

// parseRangeHeader interprets a single-range Range header. It returns the start
// offset, the length to send and the response status (200 or 206). Malformed
// headers fall back to a full response; out-of-bounds ranges are reported as an error.
func parseRangeHeader(spec string, size int64) (start, length int64, status int, err error) {
	start, length, status = 0, size, http.StatusOK
	spec = strings.TrimSpace(spec)
	if spec == "" || size <= 0 {
		return
	}
	if i := strings.IndexByte(spec, ','); i >= 0 {
		spec = spec[:i]
	}
	spec = strings.TrimSpace(spec)
	if !strings.HasPrefix(spec, "bytes=") {
		return
	}
	rangeSpec := strings.TrimSpace(strings.TrimPrefix(spec, "bytes="))
	dash := strings.IndexByte(rangeSpec, '-')
	if dash < 0 {
		return
	}
	first, last := strings.TrimSpace(rangeSpec[:dash]), strings.TrimSpace(rangeSpec[dash+1:])
	switch {
	case first == "" && last != "": // suffix range: last N bytes
		var n int64
		if n, err = strconv.ParseInt(last, 10, 64); err != nil || n <= 0 {
			err = nil
			return
		}
		n = min(n, size)
		start, length, status = size-n, n, http.StatusPartialContent
	case first != "":
		if start, err = strconv.ParseInt(first, 10, 64); err != nil {
			err = nil
			return
		}
		if start >= size {
			err = fmt.Errorf("range start %d beyond size %d", start, size)
			return
		}
		if last == "" {
			length = size - start
		} else {
			var end int64
			if end, err = strconv.ParseInt(last, 10, 64); err != nil || end < start {
				err = nil
				start, length = 0, size
				return
			}
			length = min(end, size-1) - start + 1
		}
		status = http.StatusPartialContent
	}
	return
}
