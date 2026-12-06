package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"magnetbox/internal/apperr"
	"magnetbox/internal/config"
	"magnetbox/internal/netx"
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
}

// handleSearch queries multiple torrent index APIs in parallel and merges the
// results, deduplicating by info-hash.
//
//	GET /api/search?q=QUERY&p=0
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

	items, total, sources := multiSearch(q, page)

	writeJSON(w, http.StatusOK, map[string]any{
		"query":   q,
		"page":    page,
		"total":   total,
		"results": items,
		"sources": sources,
	})
}

// multiSearch queries all configured backends in parallel and merges results.
// It never returns an error — a partial result set is preferable to a hard failure.
func multiSearch(query string, page int) ([]searchResult, int, []string) {
	type backendResult struct {
		items   []searchResult
		total   int
		name    string
		ok      bool
	}

	backends := []struct {
		name string
		fn   func(string, int) ([]searchResult, int, error)
	}{
		{"The Pirate Bay", tpbSearch},
		{"DHT Index", dhtcsvSearch},
	}
	// If the server has an HTTP proxy configured, also try BTDigg (great for Chinese content).
	if proxyURL() != "" {
		backends = append(backends, struct {
			name string
			fn   func(string, int) ([]searchResult, int, error)
		}{"BTDigg", btdiggSearch})
	}

	ch := make(chan backendResult, len(backends))
	for _, b := range backends {
		b := b
		go func() {
			items, total, err := b.fn(query, page)
			ch <- backendResult{items: items, total: total, name: b.name, ok: err == nil}
		}()
	}

	seen := make(map[string]bool)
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
			key := strings.ToLower(item.InfoHash)
			if key != "" && seen[key] {
				continue
			}
			if key != "" {
				seen[key] = true
			}
			merged = append(merged, item)
		}
	}

	// Sort by seeders descending so the best results come first.
	sort.SliceStable(merged, func(i, j int) bool {
		return merged[i].Seeders > merged[j].Seeders
	})

	return merged, totalMax, okSources
}

// proxyURL returns the first non-empty HTTP(S) proxy env var.
func proxyURL() string {
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY"} {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}

// httpClient returns a client for search backends. When a SOCKS5 endpoint is
// configured it is tried first and each connection falls back to a direct dial,
// so search keeps working even if the proxy sidecar or its upstream is down.
func httpClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	socksAddr := os.Getenv(config.EnvPrefix + "HTTP_SOCKS5")
	if socksAddr == "" {
		socksAddr = os.Getenv(config.EnvPrefix + "TORRENT_SOCKS5")
	}
	if socksAddr != "" {
		transport.Proxy = nil
		transport.DialContext = netx.NewFallbackDialer(socksAddr).DialContext
	} else {
		transport.Proxy = http.ProxyFromEnvironment
	}
	return &http.Client{Transport: transport, Timeout: 15 * time.Second}
}

// ---- The Pirate Bay (apibay.org) ----
// Returns clean JSON, accessible from mainland China.
// API: https://apibay.org/q.php?q=QUERY&cat=0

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

func tpbSearch(query string, page int) ([]searchResult, int, error) {
	u := fmt.Sprintf("https://apibay.org/q.php?q=%s&cat=0", url.QueryEscape(query))
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (Linux; Android 10) AppleWebKit/537.36")
	req.Header.Set("Accept", "application/json")

	resp, err := httpClient().Do(req)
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

	// A single "no results" sentinel row: name == "No results returned"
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
	page_items := items[start:end]

	out := make([]searchResult, 0, len(page_items))
	for _, it := range page_items {
		if it.InfoHash == "" || it.InfoHash == "0000000000000000000000000000000000000000" {
			continue
		}
		hash := strings.ToLower(it.InfoHash)
		magnet := fmt.Sprintf("magnet:?xt=urn:btih:%s&dn=%s&tr=udp%%3A%%2F%%2Ftracker.openbittorrent.com%%3A6969&tr=udp%%3A%%2F%%2Ftracker.opentrackr.org%%3A1337",
			hash, url.QueryEscape(it.Name))
		seeders, _ := strconv.Atoi(it.Seeders)
		leechers, _ := strconv.Atoi(it.Leechers)
		files, _ := strconv.Atoi(it.NumFiles)
		out = append(out, searchResult{
			Name:      it.Name,
			InfoHash:  hash,
			Magnet:    magnet,
			Size:      formatBytes(it.Size),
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
// Returns clean JSON, accessible from mainland China.
// API: https://torrents-csv.com/service/search?q=QUERY&size=SIZE&page=PAGE

type dhtItem struct {
	Infohash    string `json:"infohash"`
	Name        string `json:"name"`
	SizeBytes   int64  `json:"size_bytes"`
	Seeders     int    `json:"seeders"`
	Leechers    int    `json:"leechers"`
	CreatedUnix int64  `json:"created_unix"`
}

func dhtcsvSearch(query string, page int) ([]searchResult, int, error) {
	const pageSize = 25
	u := fmt.Sprintf("https://torrents-csv.com/service/search?q=%s&size=%d&page=%d",
		url.QueryEscape(query), pageSize, page+1)
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (Linux; Android 10) AppleWebKit/537.36")
	req.Header.Set("Accept", "application/json")

	resp, err := httpClient().Do(req)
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
		magnet := fmt.Sprintf("magnet:?xt=urn:btih:%s&dn=%s&tr=udp%%3A%%2F%%2Ftracker.openbittorrent.com%%3A6969&tr=udp%%3A%%2F%%2Ftracker.opentrackr.org%%3A1337",
			hash, url.QueryEscape(it.Name))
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
	// torrents-csv doesn't expose a total count; estimate based on page fullness
	total := (page + 1) * pageSize
	if len(payload.Torrents) == pageSize {
		total += pageSize
	}
	return out, total, nil
}

// ---- BTDigg (btdig.com) — proxy only ----
// Only attempted when HTTPS_PROXY / HTTP_PROXY is set.

func btdiggSearch(query string, page int) ([]searchResult, int, error) {
	u := fmt.Sprintf("https://btdig.com/search?q=%s&p=%d&order=0",
		url.QueryEscape(query), page)
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (Linux; Android 10) AppleWebKit/537.36 Chrome/120 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")

	resp, err := httpClient().Do(req)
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
	// Extract one_result blocks by string scanning (avoid html.Parse dependency).
	for {
		start := strings.Index(src, `class="one_result"`)
		if start < 0 {
			break
		}
		// Find the end: next one_result or end of body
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

	// Name + detail URL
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

	// Magnet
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

var searchMu sync.Mutex // unused but keeps the sync import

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
