// Package translate provides Chinese→English keyword expansion for the
// magnet search feature. It uses a built-in dictionary for common movie
// titles and actor names (instant, no network), then optionally falls back
// to the Youdao Dictionary API for unknown terms.
//
// Design goals:
//   - Zero-config: works out of the box with the built-in table
//   - Graceful degradation: if translation fails, search the original query only
//   - Short-keyword aware: handles titles, actor names, aliases, and IDs
//   - Cache: translated queries are cached to avoid repeated API calls
package translate

import (
	"strings"
	"sync"
	"time"
)

// Result is the output of a translation attempt.
type Result struct {
	Original string // the query as entered by the user
	English  string // the translated English query (may equal Original if no translation)
	Source   string  // "builtin", "youdao", or "none"
	Err     error   // non-nil if translation failed entirely
}

// Service translates Chinese queries to English for dual-language search.
type Service struct {
	mu       sync.Mutex
	cache    map[string]cacheEntry
	youdao   *youdaoProvider
	enabled  bool
}

type cacheEntry struct {
	 english string
	source  string
	expires time.Time
}

// New creates a translation service. If youdaoAppID and youdaoKey are both
// non-empty, the Youdao API is used as a fallback for unknown terms.
// Otherwise only the built-in dictionary is used.
func New(youdaoAppID, youdaoKey string, cacheTTL time.Duration) *Service {
	s := &Service{
		cache:   make(map[string]cacheEntry),
		enabled: true,
	}
	if youdaoAppID != "" && youdaoKey != "" {
		s.youdao = &youdaoProvider{appID: youdaoAppID, key: youdaoKey}
	}
	if cacheTTL > 0 {
		go s.gcLoop(cacheTTL)
	}
	return s
}

// Enabled reports whether translation is active.
func (s *Service) Enabled() bool { return s.enabled }

// Translate detects whether the query contains Chinese characters and,
// if so, returns an English equivalent. If no Chinese is detected or
// translation fails, English equals Original and Source is "none".
func (s *Service) Translate(query string) Result {
	q := strings.TrimSpace(query)
	if q == "" {
		return Result{Original: q, English: q, Source: "none"}
	}
	// If no Chinese characters, return as-is (handles IDs, English, Japanese)
	if !containsChinese(q) {
		return Result{Original: q, English: q, Source: "none"}
	}

	// Check cache
	s.mu.Lock()
	if entry, ok := s.cache[strings.ToLower(q)]; ok && time.Now().Before(entry.expires) {
		s.mu.Unlock()
		return Result{Original: q, English: entry.english, Source: entry.source}
	}
	s.mu.Unlock()

	// Try built-in dictionary first (instant, no network)
	if en, ok := builtinLookup(q); ok {
		s.cacheResult(q, en, "builtin")
		return Result{Original: q, English: en, Source: "builtin"}
	}

	// Fallback to Youdao API if configured
	if s.youdao != nil {
		if en, err := s.youdao.Translate(q); err == nil && en != "" {
			s.cacheResult(q, en, "youdao")
			return Result{Original: q, English: en, Source: "youdao"}
		}
	}

	// No translation available — search the original query only
	return Result{Original: q, English: q, Source: "none"}
}

// TranslateBoth returns both the original query and an English variant if
// translation is available. If translation is not available, only the
// original is returned.
func (s *Service) TranslateBoth(query string) (originals []string) {
	r := s.Translate(query)
	originals = append(originals, r.Original)
	if r.English != r.Original && r.Source != "none" {
		originals = append(originals, r.English)
	}
	return originals
}

func (s *Service) cacheResult(query, english, source string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cache[strings.ToLower(query)] = cacheEntry{
		english: english,
		source:  source,
		expires: time.Now().Add(24 * time.Hour),
	}
}

func (s *Service) gcLoop(ttl time.Duration) {
	ticker := time.NewTicker(ttl)
	defer ticker.Stop()
	for range ticker.C {
		s.mu.Lock()
		now := time.Now()
		for k, v := range s.cache {
			if now.After(v.expires) {
				delete(s.cache, k)
			}
		}
		s.mu.Unlock()
	}
}

// containsChinese reports whether s contains any CJK Unified Ideograph.
func containsChinese(s string) bool {
	for _, r := range s {
		if r >= 0x4e00 && r <= 0x9fff {
			return true
		}
	}
	return false
}
