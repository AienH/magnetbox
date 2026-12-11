package translate

import "strings"

// builtinLookup checks the built-in dictionary for a Chinese movie title
// and returns the English equivalent. Handles common patterns:
//   - "欢迎来X" → "Welcome to X"
//   - "X餐馆" → "X Restaurant"
//   - Common movie title translations
//   - Actor name translations
//
// Returns (english, true) if found, ("", false) otherwise.
func builtinLookup(query string) (string, bool) {
	// Normalize: strip spaces, punctuation for matching
	q := normalize(query)

	// Common movie title patterns
	if en, ok := movieTitles[q]; ok {
		return en, true
	}

	// Pattern: "欢迎来X" → "Welcome to X"
	if strings.HasPrefix(q, "欢迎来") {
		suffix := q[len("欢迎来"):]
		if en, ok := movieTitles[suffix]; ok {
			return "Welcome to " + en, true
		}
		if suffix != "" {
			return "Welcome to " + suffix, true
		}
	}

	// Pattern: "X餐馆" → "X Restaurant"
	if strings.HasSuffix(q, "餐馆") {
		prefix := q[:len(q)-len("餐馆")]
		if prefix != "" {
			return prefix + " Restaurant", true
		}
	}

	// Pattern: "X餐厅" → "X Restaurant"
	if strings.HasSuffix(q, "餐厅") {
		prefix := q[:len(q)-len("餐厅")]
		if prefix != "" {
			return prefix + " Restaurant", true
		}
	}

	// Pattern: "X酒店" → "X Hotel"
	if strings.HasSuffix(q, "酒店") {
		prefix := q[:len(q)-len("酒店")]
		if prefix != "" {
			return prefix + " Hotel", true
		}
	}

	// Pattern: "X医院" → "X Hospital"
	if strings.HasSuffix(q, "医院") {
		prefix := q[:len(q)-len("医院")]
		if prefix != "" {
			return prefix + " Hospital", true
		}
	}

	// Pattern: "X之家" → "House of X"
	if strings.HasSuffix(q, "之家") {
		prefix := q[:len(q)-len("之家")]
		if prefix != "" {
			return "House of " + prefix, true
		}
	}

	// Pattern: "X的故事" → "The Story of X"
	if strings.HasSuffix(q, "的故事") {
		prefix := q[:len(q)-len("的故事")]
		if prefix != "" {
			return "The Story of " + prefix, true
		}
	}

	// Pattern: "X大作战" → "Operation X"
	if strings.HasSuffix(q, "大作战") {
		prefix := q[:len(q)-len("大作战")]
		if prefix != "" {
			return "Operation " + prefix, true
		}
	}

	// Pattern: "X总动员" → "X Incident"
	if strings.HasSuffix(q, "总动员") {
		prefix := q[:len(q)-len("总动员")]
		if prefix != "" {
			return prefix + " Incident", true
		}
	}

	// Pattern: "X传奇" → "Legend of X"
	if strings.HasSuffix(q, "传奇") {
		prefix := q[:len(q)-len("传奇")]
		if prefix != "" {
			return "Legend of " + prefix, true
		}
	}

	// Pattern: "X行动" → "Operation X"
	if strings.HasSuffix(q, "行动") {
		prefix := q[:len(q)-len("行动")]
		if prefix != "" {
			return "Operation " + prefix, true
		}
	}

	// Pattern: "X特工" → "Agent X"
	if strings.HasSuffix(q, "特工") {
		prefix := q[:len(q)-len("特工")]
		if prefix != "" {
			return "Agent " + prefix, true
		}
	}

	// Pattern: "X复仇记" → "Revenge of X"
	if strings.HasSuffix(q, "复仇记") {
		prefix := q[:len(q)-len("复仇记")]
		if prefix != "" {
			return "Revenge of " + prefix, true
		}
	}

	// Pattern: "X奇缘" → "Fortune of X"
	if strings.HasSuffix(q, "奇缘") {
		prefix := q[:len(q)-len("奇缘")]
		if prefix != "" {
			return "Fortune of " + prefix, true
		}
	}

	// Try word-by-word translation for mixed queries
	if en, ok := tryWordByWord(q); ok {
		return en, true
	}

	return "", false
}

// normalize strips spaces, punctuation, and converts to lowercase for matching.
func normalize(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			continue
		}
		if r >= 0x3000 && r <= 0x303f { // CJK punctuation
			continue
		}
		if r >= 0xff00 && r <= 0xffef { // Fullwidth ASCII
			continue
		}
		b.WriteRune(r)
	}
	return strings.ToLower(b.String())
}

// tryWordByWord attempts to translate a query by splitting on common
// separators (-· _ space) and translating each segment.
func tryWordByWord(q string) (string, bool) {
	parts := splitSeparators(q)
	if len(parts) <= 1 {
		return "", false
	}

	var translated []string
	allFound := true
	for _, p := range parts {
		if en, ok := movieTitles[p]; ok {
			translated = append(translated, en)
		} else {
			allFound = false
			break
		}
	}
	if allFound && len(translated) > 0 {
		return strings.Join(translated, " "), true
	}
	return "", false
}

func splitSeparators(s string) []string {
	var parts []string
	var current strings.Builder
	for _, r := range s {
		if r == '·' || r == '-' || r == '_' || r == ' ' || r == '.' {
			if current.Len() > 0 {
				parts = append(parts, current.String())
				current.Reset()
			}
		} else {
			current.WriteRune(r)
		}
	}
	if current.Len() > 0 {
		parts = append(parts, current.String())
	}
	return parts
}
