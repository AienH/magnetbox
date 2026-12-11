package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"magnetbox/internal/apperr"
	"magnetbox/internal/translate"
)

// searchResult is one item returned by GET /api/search.
type searchResult struct {
	Name      string `json:"name"`
	InfoHash  string `json:"infoHash,omitempty"`
	Magnet    string `json:"magnet,omitempty"`
	Size      string `json:"size,omitempty"`
	Seeders   int    `json:"seeders,omitempty"`
	Leechers  int    `json:"leechers,omitempty"`
	Files     int    `json:"files,omitempty"`
	Age       string `json:"age,omitempty"`
	Source    string `json:"source,omitempty"`
	DetailURL string `json:"detailUrl,omitempty"`
	// Quality is a 0-100 score: higher means more likely to be a complete,
	// actively-seeded, correctly-named resource.
	Quality int `json:"quality,omitempty"`
	// QualityLabel is a short human-readable tag.
	QualityLabel string `json:"qualityLabel,omitempty"`
	// Suspicious marks results whose name or size looks fake or mislabeled.
	Suspicious bool `json:"suspicious,omitempty"`
	// MatchedQuery indicates which query (Chinese or English) matched this result.
	MatchedQuery string `json:"matchedQuery,omitempty"`
}

// handleSearch queries multiple torrent index APIs in parallel and merges the
// results, deduplicating by info-hash.
//
// When the query contains Chinese characters, it is automatically translated
// to English and both languages are searched simultaneously. Results are
// merged, deduplicated, and ranked by relevance.
//
//	GET /api/search?q=QUERY&p=0&seedless=0
func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		s.respondError(w, r, apperr.BadRequest("missing_query", "参数 q 不能为空"))
		return
	}
	page := 0
	if ps := r.URL.Query().Get("p"); ps != "" {
		if n, err := strconv.Atoi(ps); err == nil && n >= 0 {
			page = n
		}
	}
	// seedless=1 includes results with 0 seeders; default filters them out.
	includeSeedless := r.URL.Query().Get("seedless") == "1"

	// Translate Chinese queries to English for dual-language search
	var queries []string
	var translationInfo *translate.Result
	if s.tr != nil && s.tr.Enabled() {
		tr := s.tr.Translate(q)
		if tr.Source != "none" {
			translationInfo = &tr
			queries = []string{tr.Original, tr.English}
		} else {
			queries = []string{q}
		}
	} else {
		queries = []string{q}
	}

	items, total, sources := multiSearch(queries, page, s.search, s.settings.Proxy().Enabled, includeSeedless)

	resp := map[string]any{
		"query":           q,
		"page":            page,
		"total":           total,
		"results":         items,
		"sources":         sources,
		"includeSeedless": includeSeedless,
	}
	if translationInfo != nil {
		resp["translatedQuery"] = translationInfo.English
		resp["translationSource"] = translationInfo.Source
	}

	writeJSON(w, http.StatusOK, resp)
}

// multiSearch queries all configured backends for each query in parallel and
// merges results. It never returns an error — a partial result set is preferable
// to a hard failure.
func multiSearch(queries []string, page int, client *http.Client, proxyEnabled bool, includeSeedless bool) ([]searchResult, int, []string) {
	type backendResult struct {
		items []searchResult
		total int
		name  string
		ok    bool
	}

	// Build backend list
	backends := []struct {
		name string
		fn   func(*http.Client, string, int) ([]searchResult, int, error)
	}{
		{"The Pirate Bay", tpbSearch},
		{"DHT Index", dhtcsvSearch},
	}
	// BTDigg and Snowfl are only reachable from some networks: try them when
	// the outbound proxy switch is on.
	if proxyEnabled {
		backends = append(backends, struct {
			name string
			fn   func(*http.Client, string, int) ([]searchResult, int, error)
		}{"BTDigg", btdiggSearch})
		backends = append(backends, struct {
			name string
			fn   func(*http.Client, string, int) ([]searchResult, int, error)
		}{"Snowfl", snowflSearch})
	}

	// Search each query against all backends in parallel
	type queryResult struct {
		items   []searchResult
		total   int
		sources []string
	}
	qCh := make(chan queryResult, len(queries))
	for _, query := range queries {
		query := query
		go func() {
			items, total, sources := searchOneQuery(query, page, client, backends)
			qCh <- queryResult{items: items, total: total, sources: sources}
		}()
	}

	// Merge results from all queries
	seen := make(map[string]bool)       // by info-hash
	seenName := make(map[string]bool)   // by normalized name
	var merged []searchResult
	totalMax := 0
	allSources := make(map[string]bool)

	for range queries {
		qr := <-qCh
		if qr.total > totalMax {
			totalMax = qr.total
		}
		for _, src := range qr.sources {
			allSources[src] = true
		}
		for _, item := range qr.items {
			// Score quality for every result before dedup/filter
			scoreQuality(&item)

			// Deduplicate by info-hash first
			key := strings.ToLower(item.InfoHash)
			if key != "" && seen[key] {
				continue
			}
			if key != "" {
				seen[key] = true
			}
			// Deduplicate by normalized name (catches re-uploads with different hashes)
			nameKey := normalizeName(item.Name)
			if nameKey != "" && seenName[nameKey] {
				continue
			}
			if nameKey != "" {
				seenName[nameKey] = true
			}
			// Filter seedless results unless the user asked to see them
			if !includeSeedless && item.Seeders == 0 {
				continue
			}
			merged = append(merged, item)
		}
	}

	// Sort by quality score descending, then seeders descending
	sort.SliceStable(merged, func(i, j int) bool {
		if merged[i].Quality != merged[j].Quality {
			return merged[i].Quality > merged[j].Quality
		}
		return merged[i].Seeders > merged[j].Seeders
	})

	// Collect sources
	var okSources []string
	for src := range allSources {
		okSources = append(okSources, src)
	}
	sort.Strings(okSources)

	return merged, totalMax, okSources
}

// searchOneQuery searches all backends for a single query and returns merged results.
func searchOneQuery(query string, page int, client *http.Client, backends []struct {
	name string
	fn   func(*http.Client, string, int) ([]searchResult, int, error)
}) ([]searchResult, int, []string) {
	type backendResult struct {
		items []searchResult
		total int
		name  string
		ok    bool
	}

	ch := make(chan backendResult, len(backends))
	for _, b := range backends {
		b := b
		go func() {
			items, total, err := b.fn(client, query, page)
			ch <- backendResult{items: items, total: total, name: b.name, ok: err == nil}
		}()
	}

	var merged []searchResult
	totalMax := 0
	var okSources []string

	for range backends {
		res := <-ch
		if !res.ok {
			continue
		}
		okSources = append(okSources, res.name)
		if res.total > totalMax {
			totalMax = res.total
		}
		for _, item := range res.items {
			// Mark which query matched this result
			item.MatchedQuery = query
			merged = append(merged, item)
		}
	}

	return merged, totalMax, okSources
}

// scoreQuality computes a 0-100 quality score and sets the QualityLabel and
// Suspicious flags. It mutates the searchResult in place.
//
// Scoring factors:
//   - Seeders (weight 50): the single most important signal. 0 seeders = dead torrent.
//   - Source reliability (weight 15): TPB > DHT > Snowfl > BTDigg.
//   - File count (weight 10): single-file torrents are simpler and more reliable.
//   - Size reasonableness (weight 10): too-small files are likely fake or samples.
func scoreQuality(r *searchResult) {
	score := 0

	// Seeders (0-50)
	switch {
	case r.Seeders >= 100:
		score += 50
	case r.Seeders >= 20:
		score += 40
	case r.Seeders >= 5:
		score += 30
	case r.Seeders >= 2:
		score += 20
	case r.Seeders >= 1:
		score += 10
	default:
		score += 0
	}

	// Source reliability (0-15)
	switch r.Source {
	case "TPB":
		score += 15
	case "DHT":
		score += 12
	case "Snowfl":
		score += 10
	case "BTDigg":
		score += 8
	default:
		score += 5
	}

	// File count (0-10): single file is ideal for movies.
	switch {
	case r.Files == 1:
		score += 10
	case r.Files > 1 && r.Files <= 5:
		score += 7
	case r.Files > 5:
		score += 3
	default:
		score += 5
	}

	// Size reasonableness (0-10): detect suspiciously small files.
	if r.Size != "" {
		if n, err := parseSizeBytes(r.Size); err == nil {
			switch {
			case n < 100<<20: // < 100 MB
				score += 0
			case n < 500<<20: // < 500 MB
				score += 3
			case n >= 500<<20 && n <= 20<<30: // 500 MB - 20 GB
				score += 10
			case n > 20<<30: // > 20 GB (could be a collection or 4K remux)
				score += 7
			}
		}
	}

	r.Quality = score
	if score > 100 {
		score = 100
	}

	// Suspicious detection
	r.Suspicious = isSuspicious(r.Name, r.Size, r.Seeders)

	// Quality label
	switch {
	case r.Seeders == 0:
		r.QualityLabel = "无种子"
	case r.Seeders < 3:
		r.QualityLabel = "种子少"
	case score >= 70:
		r.QualityLabel = "推荐"
	case score >= 45:
		r.QualityLabel = "可用"
	default:
		r.QualityLabel = "一般"
	}
}

// isSuspicious checks for patterns that indicate a fake, password-protected,
// or mislabeled file.
func isSuspicious(name, size string, seeders int) bool {
	lower := strings.ToLower(name)
	suspiciousPatterns := []string{
		"fake", "password", "passwort", "crack", "keygen",
		"sample", " trailer", "demo", "promo",
		"adware", "spyware", "trojan", "virus",
		"yts", "rarbg", "ettv",
	}
	for _, p := range suspiciousPatterns {
		if strings.Contains(lower, p) {
			return true
		}
	}
	// Suspiciously small size for a video file
	if size != "" {
		if n, err := parseSizeBytes(size); err == nil && n < 50<<20 {
			if strings.Contains(lower, ".mp4") || strings.Contains(lower, ".mkv") ||
				strings.Contains(lower, ".avi") || strings.Contains(lower, ".ts") {
				return true
			}
		}
	}
	return false
}

// normalizeName strips quality tags, resolution, codec info, and common
// separators to produce a canonical key for name-based deduplication.
func normalizeName(name string) string {
	s := strings.ToLower(name)
	noise := []string{
		"1080p", "2160p", "720p", "480p", "4k", "uhd", "hd",
		"bluray", "blu-ray", "bdrip", "brrip", "webrip", "web-dl", "webdl",
		"web", "h264", "h265", "x264", "x265", "hevc", "avc",
		"aac", "ac3", "dts", "flac", "mp3", "5.1", "2.0",
		"proper", "repack", "extended", "unrated", "remastered",
		"dual", "audio", "sub", "subs", "subbed",
		"english", "eng", "chi", "chs", "cht", "gb", "国语", "中字",
		"2026", "2025", "2024", "2023", "2022", "2021", "2020",
		"hc", "hdc", "hdcnow", "fgt", "chd", "dimo", "tlf",
		"rarbg", "yts", "ettv",
	}
	for _, n := range noise {
		s = strings.ReplaceAll(s, n, " ")
	}
	s = strings.NewReplacer(".", " ", "_", " ", "-", " ", "+", " ").Replace(s)
	fields := strings.Fields(s)
	return strings.Join(fields, " ")
}

// parseSizeBytes converts a human-readable size string ("3.08 GB") to bytes.
func parseSizeBytes(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("empty")
	}
	units := []struct {
		suffix string
		mult   int64
	}{
		{"tb", 1 << 40}, {"gb", 1 << 30}, {"mb", 1 << 20}, {"kb", 1 << 10},
		{"t", 1 << 40}, {"g", 1 << 30}, {"m", 1 << 20}, {"k", 1 << 10},
	}
	lower := strings.ToLower(s)
	for _, u := range units {
		if strings.HasSuffix(lower, u.suffix) {
			n, err := strconv.ParseFloat(strings.TrimSpace(s[:len(s)-len(u.suffix)]), 64)
			if err != nil {
				return 0, err
			}
			return int64(n * float64(u.mult)), nil
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, err
	}
	return n, nil
}

// ---- The Pirate Bay (apibay.org) ----

type tpbItem struct {
	Name     string `json:"name"`
	InfoHash string `json:"info_hash"`
	Seeders  string `json:"seeders"`
	Leechers string `json:"leechers"`
	Size     string `json:"size"`
	NumFiles string `json:"num_files"`
	Added    string `json:"added"`
	Category string `json:"category"`
}

func tpbSearch(client *http.Client, query string, page int) ([]searchResult, int, error) {
	u := fmt.Sprintf("https://apibay.org/q.php?q=%s&cat=0", url.QueryEscape(query))
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (Linux; Android 10) AppleWebKit/537.36")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("apibay returned %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, 0, err
	}

	var items []tpbItem
	if err := json.Unmarshal(body, &items); err != nil {
		return nil, 0, fmt.Errorf("apibay parse: %w", err)
	}

	if len(items) == 1 && strings.Contains(items[0].Name, "No results") {
		return nil, 0, nil
	}

	const pageSize = 30
	start := page * pageSize
	end := start + pageSize
	if start >= len(items) {
		return nil, len(items), nil
	}
	if end > len(items) {
		end = len(items)
	}
	pageItems := items[start:end]

	out := make([]searchResult, 0, len(pageItems))
	for _, it := range pageItems {
		if it.InfoHash == "" || it.InfoHash == "0000000000000000000000000000000000000000" {
			continue
		}
		hash := strings.ToLower(it.InfoHash)
		sizeBytes, _ := strconv.ParseInt(strings.TrimSpace(it.Size), 10, 64)
		magnet := buildMagnet(hash, it.Name, sizeBytes)
		seeders, _ := strconv.Atoi(it.Seeders)
		leechers, _ := strconv.Atoi(it.Leechers)
		files, _ := strconv.Atoi(it.NumFiles)
		out = append(out, searchResult{
			Name:      it.Name,
			InfoHash:  hash,
			Magnet:    magnet,
			Size:      formatBytesInt(sizeBytes),
			Seeders:   seeders,
			Leechers:  leechers,
			Files:     files,
			Source:    "TPB",
			DetailURL: "https://thepiratebay.org/description.php?id=0",
		})
	}
	return out, len(items), nil
}

// ---- torrents-csv.com (DHT index) ----

type dhtItem struct {
	Infohash    string `json:"infohash"`
	Name        string `json:"name"`
	SizeBytes   int64  `json:"size_bytes"`
	Seeders     int    `json:"seeders"`
	Leechers    int    `json:"leechers"`
	CreatedUnix int64  `json:"created_unix"`
}

func dhtcsvSearch(client *http.Client, query string, page int) ([]searchResult, int, error) {
	const pageSize = 25
	u := fmt.Sprintf("https://torrents-csv.com/service/search?q=%s&size=%d&page=%d",
		url.QueryEscape(query), pageSize, page+1)
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (Linux; Android 10) AppleWebKit/537.36")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("torrents-csv returned %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, 0, err
	}

	var payload struct {
		Torrents []dhtItem `json:"torrents"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, 0, fmt.Errorf("torrents-csv parse: %w", err)
	}

	out := make([]searchResult, 0, len(payload.Torrents))
	for _, it := range payload.Torrents {
		if it.Infohash == "" {
			continue
		}
		hash := strings.ToLower(it.Infohash)
		magnet := buildMagnet(hash, it.Name, it.SizeBytes)
		age := ""
		if it.CreatedUnix > 0 {
			age = formatAge(it.CreatedUnix)
		}
		out = append(out, searchResult{
			Name:     it.Name,
			InfoHash: hash,
			Magnet:   magnet,
			Size:     formatBytesInt(it.SizeBytes),
			Seeders:  it.Seeders,
			Leechers: it.Leechers,
			Age:      age,
			Source:   "DHT",
		})
	}
	total := (page + 1) * pageSize
	if len(payload.Torrents) == pageSize {
		total += pageSize
	}
	return out, total, nil
}

// ---- Snowfl (snowfl.com) ----

type snowflItem struct {
	Hash      string `json:"hash"`
	Name      string `json:"name"`
	SizeBytes int64  `json:"size"`
	Seeders   int    `json:"seeders"`
	Leechers  int    `json:"leechers"`
}

func snowflSearch(client *http.Client, query string, page int) ([]searchResult, int, error) {
	u := fmt.Sprintf("https://snowfl.com/api/v1/search?q=%s&p=%d", url.QueryEscape(query), page+1)
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (Linux; Android 10) AppleWebKit/537.36")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("snowfl returned %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, 0, err
	}

	var payload struct {
		Torrents []snowflItem `json:"torrents"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, 0, fmt.Errorf("snowfl parse: %w", err)
	}

	out := make([]searchResult, 0, len(payload.Torrents))
	for _, it := range payload.Torrents {
		if it.Hash == "" {
			continue
		}
		hash := strings.ToLower(it.Hash)
		magnet := buildMagnet(hash, it.Name, it.SizeBytes)
		out = append(out, searchResult{
			Name:     it.Name,
			InfoHash: hash,
			Magnet:   magnet,
			Size:     formatBytesInt(it.SizeBytes),
			Seeders:  it.Seeders,
			Leechers: it.Leechers,
			Source:   "Snowfl",
		})
	}
	const pageSize = 20
	total := (page + 1) * pageSize
	if len(payload.Torrents) == pageSize {
		total += pageSize
	}
	return out, total, nil
}

// ---- BTDigg (btdig.com) — proxy only ----

func btdiggSearch(client *http.Client, query string, page int) ([]searchResult, int, error) {
	u := fmt.Sprintf("https://btdig.com/search?q=%s&p=%d&order=0",
		url.QueryEscape(query), page)
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (Linux; Android 10) AppleWebKit/537.36 Chrome/120 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")

	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("btdig returned %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, 0, err
	}

	total := 0
	if idx := strings.Index(string(body), " results found"); idx > 0 {
		start := idx - 1
		for start > 0 && (body[start-1] >= '0' && body[start-1] <= '9' || body[start-1] == ',') {
			start--
		}
		s := strings.ReplaceAll(string(body[start:idx]), ",", "")
		if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
			total = n
		}
	}

	items, err := parseBTDiggHTML(string(body))
	return items, total, err
}

func parseBTDiggHTML(src string) ([]searchResult, error) {
	var results []searchResult
	for {
		start := strings.Index(src, `class="one_result"`)
		if start < 0 {
			break
		}
		next := strings.Index(src[start+1:], `class="one_result"`)
		var block string
		if next < 0 {
			block = src[start:]
			src = ""
		} else {
			block = src[start : start+1+next]
			src = src[start+1+next:]
		}
		r := extractBTDiggBlock(block)
		if r.Name != "" {
			results = append(results, r)
		}
	}
	return results, nil
}

func extractBTDiggBlock(block string) searchResult {
	var r searchResult
	r.Source = "BTDigg"

	if i := strings.Index(block, `class="torrent_name"`); i >= 0 {
		sub := block[i:]
		if a := strings.Index(sub, "<a "); a >= 0 {
			sub = sub[a:]
			href := extractAttr(sub, "href")
			if href != "" {
				r.DetailURL = "https://btdig.com" + href
				if idx := strings.Index(href, "/"); idx >= 0 {
					parts := strings.Split(href, "/")
					for _, p := range parts {
						if len(p) == 40 {
							r.InfoHash = strings.ToLower(p)
						}
					}
				}
			}
			if end := strings.Index(sub, "</a>"); end > 0 {
				r.Name = stripTags(sub[:end])
			}
		}
	}

	if i := strings.Index(block, "magnet:?xt=urn:btih:"); i >= 0 {
		end := strings.IndexAny(block[i:], `"' `)
		if end > 0 {
			r.Magnet = block[i : i+end]
		} else {
			r.Magnet = block[i:]
		}
		if r.InfoHash == "" {
			h := strings.TrimPrefix(r.Magnet, "magnet:?xt=urn:btih:")
			if idx := strings.IndexAny(h, "&"); idx > 0 {
				h = h[:idx]
			}
			r.InfoHash = strings.ToLower(h)
		}
	}

	return r
}

func extractAttr(tag, attr string) string {
	needle := attr + `="`
	i := strings.Index(tag, needle)
	if i < 0 {
		needle = attr + `='`
		i = strings.Index(tag, needle)
		if i < 0 {
			return ""
		}
	}
	val := tag[i+len(needle):]
	end := strings.IndexAny(val, `"'`)
	if end < 0 {
		return val
	}
	return val[:end]
}

func stripTags(s string) string {
	var b strings.Builder
	inTag := false
	for _, c := range s {
		if c == '<' {
			inTag = true
			continue
		}
		if c == '>' {
			inTag = false
			continue
		}
		if !inTag {
			b.WriteRune(c)
		}
	}
	return strings.TrimSpace(b.String())
}

// ---- shared helpers ----

// buildMagnet constructs a magnet link with a rich set of trackers so the
// torrent can find peers even if some trackers are down.
func buildMagnet(hash, name string, sizeBytes int64) string {
	trackers := []string{
		"udp://tracker.openbittorrent.com:6969/announce",
		"udp://tracker.opentrackr.org:1337/announce",
		"udp://exodus.desync.com:6969/announce",
		"udp://tracker.torrent.eu.org:451/announce",
		"udp://open.stealth.si:80/announce",
		"http://tracker.opentrackr.org:1337/announce",
		"http://open.tracker.cl:1337/announce",
		"http://tracker.dler.org:6969/announce",
		"https://tracker.zhuqiy.com:443/announce",
		"https://tracker.renfei.net:443/announce",
	}
	var tr strings.Builder
	for _, t := range trackers {
		tr.WriteString("&tr=")
		tr.WriteString(url.QueryEscape(t))
	}
	return fmt.Sprintf("magnet:?xt=urn:btih:%s&dn=%s%s", hash, url.QueryEscape(name), tr.String())
}

func formatBytes(sizeStr string) string {
	n, err := strconv.ParseInt(strings.TrimSpace(sizeStr), 10, 64)
	if err != nil {
		return sizeStr
	}
	return formatBytesInt(n)
}

func formatBytesInt(n int64) string {
	switch {
	case n >= 1<<40:
		return fmt.Sprintf("%.2f TB", float64(n)/(1<<40))
	case n >= 1<<30:
		return fmt.Sprintf("%.2f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func formatAge(unixSec int64) string {
	d := time.Since(time.Unix(unixSec, 0))
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时前", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%d 天前", int(d.Hours()/24))
	case d < 365*24*time.Hour:
		return fmt.Sprintf("%d 个月前", int(d.Hours()/(24*30)))
	default:
		return fmt.Sprintf("%d 年前", int(d.Hours()/(24*365)))
	}
}

// ensure unused imports are referenced
var _ = sync.Mutex{}
var _ = translate.Result{}
