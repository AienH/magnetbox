package translate

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// youdaoProvider uses the Youdao Dictionary API for Chinese→English
// translation of unknown terms.
//
// Free tier:
//   - No billing account required
//   - QPS limit: ~5 requests per second (personal use)
//   - No monthly quota cap for personal use
//   - Best for short keywords (titles, names, phrases)
//
// API docs: http://open.youdao.com/faq/243/313/190.html
type youdaoProvider struct {
	appID  string
	key    string
	client *http.Client
}

const youdaoAPI = "https://openapi.youdao.com/api"

// Translate calls the Youdao API and returns the English translation.
func (y *youdaoProvider) Translate(query string) (string, error) {
	if y.client == nil {
		y.client = &http.Client{Timeout: 10 * time.Second}
	}

	// Build sign string: appid + q + salt + key
	salt := fmt.Sprintf("%d", time.Now().UnixNano())
	signStr := y.appID + query + salt + y.key
	h := md5.Sum([]byte(signStr))
	sign := hex.EncodeToString(h[:])

	// Build form data
	form := url.Values{}
	form.Set("q", query)
	form.Set("from", "AUTO")
	form.Set("to", "en")
	form.Set("appKey", y.appID)
	form.Set("salt", salt)
	form.Set("sign", sign)
	form.Set("signType", "v3")
	form.Set("curtain", "0")

	resp, err := y.client.PostForm(youdaoAPI, form)
	if err != nil {
		return "", fmt.Errorf("youdao request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return "", fmt.Errorf("youdao returned %d", resp.StatusCode)
	}

	// Parse response: {"translation": ["English text"]}
	var result struct {
		Translation []string `json:"translation"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("youdao parse: %w", err)
	}
	if len(result.Translation) == 0 {
		return "", fmt.Errorf("youdao: empty translation")
	}
	return strings.Join(result.Translation, " "), nil
}
