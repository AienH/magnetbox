package engine

import (
	"testing"

	"golang.org/x/time/rate"
)

// The BitTorrent engine refuses to open peer connections while the download limiter has
// no tokens, so "unlimited" must be represented by an Inf limiter with a positive burst.
func TestUnlimitedLimiterHasTokens(t *testing.T) {
	for _, l := range []*rate.Limiter{newLimiter(0), newLimiter(1 << 20)} {
		applyLimit(l, 0)
		if l.Tokens() <= 0 {
			t.Fatalf("unlimited limiter must report tokens, got %v", l.Tokens())
		}
		if l.Limit() != rate.Inf {
			t.Fatalf("expected infinite limit, got %v", l.Limit())
		}
	}
	if got := limitValue(newLimiter(0)); got != 0 {
		t.Fatalf("limitValue(unlimited) = %d, want 0", got)
	}
}

func TestLimitedLimiterBurstCoversReads(t *testing.T) {
	for _, bps := range []int64{1, 100, 64 << 10, 10 << 20, 1 << 30} {
		l := newLimiter(bps)
		applyLimit(l, bps)
		if l.Burst() < readChunk {
			t.Fatalf("limit %d: burst %d must absorb a %d byte read", bps, l.Burst(), readChunk)
		}
		if int64(l.Limit()) != bps {
			t.Fatalf("limit %d: got %v", bps, l.Limit())
		}
	}
}

func TestClassify(t *testing.T) {
	cases := map[string]string{
		"magnet:?xt=urn:btih:990901f750ce33d64c04244ce04e7fc585bfe707": KindBT,
		"990901f750ce33d64c04244ce04e7fc585bfe707":                    KindBT,
		"https://example.com/file.torrent":                            KindBT,
		"https://example.com/file.torrent?x=1":                        KindBT,
		"https://example.com/movie.mkv":                               KindHTTP,
		"ftp://example.com/file":                                      KindHTTP,
	}
	for in, want := range cases {
		if got := classify(in); got != want {
			t.Errorf("classify(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSplitSegments(t *testing.T) {
	segs := splitSegments(100<<20, true, 8)
	if len(segs) != 8 || segs[0].Start != 0 || segs[7].End != 100<<20-1 {
		t.Fatalf("unexpected split: %+v", segs)
	}
	for i := 1; i < len(segs); i++ {
		if segs[i].Start != segs[i-1].End+1 {
			t.Fatalf("segments are not contiguous: %+v", segs)
		}
	}
	if got := splitSegments(100<<20, false, 8); len(got) != 1 || got[0].End != 100<<20-1 {
		t.Fatalf("range-less server must use a single segment: %+v", got)
	}
	if got := splitSegments(-1, false, 8); len(got) != 1 || got[0].End != -1 {
		t.Fatalf("unknown size must stream to EOF: %+v", got)
	}
	if got := splitSegments(100, true, 8); len(got) != 1 {
		t.Fatalf("tiny file must not be split: %+v", got)
	}
}

func TestSanitizeFilename(t *testing.T) {
	cases := map[string]string{
		`a/b\c:d*e?f"g<h>i|j.txt`: "a_b_c_d_e_f_g_h_i_j.txt",
		"  spaced  name.mp4  ":     "spaced  name.mp4",
		"movie.part":               "movie.part_",
		"":                         "",
	}
	for in, want := range cases {
		if got := sanitizeFilename(in); got != want {
			t.Errorf("sanitizeFilename(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFilenameFromDisposition(t *testing.T) {
	cases := map[string]string{
		`attachment; filename="movie.mkv"`:                      "movie.mkv",
		`attachment; filename*=UTF-8''%E7%94%B5%E5%BD%B1.mkv`:   "电影.mkv",
		`attachment; filename=plain.zip; filename*=UTF-8''x.zip`: "x.zip",
		``:                                                       "",
	}
	for in, want := range cases {
		if got := filenameFromDisposition(in); got != want {
			t.Errorf("filenameFromDisposition(%q) = %q, want %q", in, got, want)
		}
	}
}
