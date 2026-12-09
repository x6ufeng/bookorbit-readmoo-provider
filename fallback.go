package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

// fallbackFinder locates Readmoo book IDs via an external search engine when Readmoo's own
// store search hides suspended (offshelf / 銷售結束) titles.
type fallbackFinder interface {
	Name() string
	FindBookIDs(ctx context.Context, searchQuery string, limit int) ([]string, error)
}

var reReadmooBookURLInText = regexp.MustCompile(`(?i)https?://(?:(?:www|m)\.)?readmoo\.com/book/(\d{10,20})`)

func extractBookIDsFromText(text string, limit int) []string {
	matches := reReadmooBookURLInText.FindAllStringSubmatch(text, -1)
	var out []string
	seen := map[string]bool{}
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		id := m[1]
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out
}

func newFallbackFindersFromEnv() []fallbackFinder {
	client := &http.Client{Timeout: 8 * time.Second}
	var finders []fallbackFinder

	if raw := strings.TrimRight(strings.TrimSpace(os.Getenv("SEARXNG_URL")), "/"); raw != "" {
		finders = append(finders, &searxngFinder{
			baseURL: raw,
			client:  client,
		})
	}
	if key := strings.TrimSpace(os.Getenv("TAVILY_API_KEY")); key != "" {
		finders = append(finders, &tavilyFinder{
			endpoint: "https://api.tavily.com/search",
			apiKey:   key,
			client:   client,
		})
	}
	if key := strings.TrimSpace(os.Getenv("BRAVE_API_KEY")); key != "" {
		finders = append(finders, &braveFinder{
			endpoint: "https://api.search.brave.com/res/v1/web/search",
			apiKey:   key,
			client:   client,
		})
	}
	return finders
}

// --- SearXNG fallback (supports JSON when enabled, automatically falls back to HTML) ---

type searxngFinder struct {
	baseURL string
	client  *http.Client
}

func (f *searxngFinder) Name() string { return "searxng" }

func (f *searxngFinder) FindBookIDs(ctx context.Context, searchQuery string, limit int) ([]string, error) {
	// 1. Try JSON format first.
	jsonParams := url.Values{}
	jsonParams.Set("q", searchQuery)
	jsonParams.Set("format", "json")
	jsonURL := f.baseURL + "/search?" + jsonParams.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jsonURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", defaultUA)

	resp, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	resp.Body.Close()
	if readErr != nil {
		return nil, readErr
	}

	if resp.StatusCode == http.StatusOK {
		var parsed struct {
			Results []struct {
				URL string `json:"url"`
			} `json:"results"`
		}
		if err := json.Unmarshal(body, &parsed); err == nil {
			var ids []string
			seen := map[string]bool{}
			for _, r := range parsed.Results {
				for _, id := range extractBookIDsFromText(r.URL, limit) {
					if !seen[id] {
						seen[id] = true
						ids = append(ids, id)
						if len(ids) >= limit {
							return ids, nil
						}
					}
				}
			}
			return ids, nil
		}
	}

	// 2. If JSON is disabled (403 on default SearXNG settings.yml) or non-JSON, query HTML search.
	htmlParams := url.Values{}
	htmlParams.Set("q", searchQuery)
	htmlURL := f.baseURL + "/search?" + htmlParams.Encode()

	req2, err := http.NewRequestWithContext(ctx, http.MethodGet, htmlURL, nil)
	if err != nil {
		return nil, err
	}
	req2.Header.Set("Accept", "text/html,application/xhtml+xml")
	req2.Header.Set("User-Agent", defaultUA)

	resp2, err := f.client.Do(req2)
	if err != nil {
		return nil, err
	}
	htmlBody, readErr2 := io.ReadAll(io.LimitReader(resp2.Body, 2<<20))
	resp2.Body.Close()
	if readErr2 != nil {
		return nil, readErr2
	}
	if resp2.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("searxng returned HTTP %d", resp2.StatusCode)
	}
	return extractBookIDsFromText(string(htmlBody), limit), nil
}

// --- Tavily Search API fallback ---

type tavilyFinder struct {
	endpoint string
	apiKey   string
	client   *http.Client
}

func (f *tavilyFinder) Name() string { return "tavily" }

func (f *tavilyFinder) FindBookIDs(ctx context.Context, searchQuery string, limit int) ([]string, error) {
	payload, _ := json.Marshal(map[string]any{
		"api_key":         f.apiKey,
		"query":           searchQuery,
		"max_results":     max(limit, 5),
		"include_domains": []string{"readmoo.com"},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if readErr != nil {
		return nil, readErr
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tavily returned HTTP %d", resp.StatusCode)
	}

	var parsed struct {
		Results []struct {
			URL string `json:"url"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, err
	}
	var ids []string
	seen := map[string]bool{}
	for _, r := range parsed.Results {
		for _, id := range extractBookIDsFromText(r.URL, limit) {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
				if len(ids) >= limit {
					return ids, nil
				}
			}
		}
	}
	return ids, nil
}

// --- Brave Search API fallback ---

type braveFinder struct {
	endpoint string
	apiKey   string
	client   *http.Client
}

func (f *braveFinder) Name() string { return "brave" }

func (f *braveFinder) FindBookIDs(ctx context.Context, searchQuery string, limit int) ([]string, error) {
	params := url.Values{}
	params.Set("q", searchQuery)
	params.Set("count", fmt.Sprintf("%d", max(limit, 5)))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.endpoint+"?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Subscription-Token", f.apiKey)

	resp, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if readErr != nil {
		return nil, readErr
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("brave search returned HTTP %d", resp.StatusCode)
	}

	var parsed struct {
		Web struct {
			Results []struct {
				URL string `json:"url"`
			} `json:"results"`
		} `json:"web"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, err
	}
	var ids []string
	seen := map[string]bool{}
	for _, r := range parsed.Web.Results {
		for _, id := range extractBookIDsFromText(r.URL, limit) {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
				if len(ids) >= limit {
					return ids, nil
				}
			}
		}
	}
	return ids, nil
}

func cleanSearchTerms(raw string) string {
	s := reNonWord.ReplaceAllString(raw, " ")
	return strings.TrimSpace(reSpaces.ReplaceAllString(s, " "))
}

func buildFallbackQueries(q Query) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	// Do NOT wrap CJK titles in exact quotes: Simplified vs Traditional titles and punctuation
	// differences (e.g. 审判者传奇2：炽焰 vs 審判者傳奇2：熾焰) fail exact-phrase search.
	if isbn := cleanISBN(q.ISBN); isbn != "" {
		add("site:readmoo.com/book " + isbn)
	}
	title := cleanSearchTerms(q.Title)
	author := cleanSearchTerms(q.Author)
	if title != "" && author != "" {
		add("site:readmoo.com/book " + title + " " + author)
	}
	if title != "" {
		add("site:readmoo.com/book " + title)
	}
	return out
}

func (s *readmooSource) searchFallbackIDs(ctx context.Context, q Query, limit int) []string {
	if len(s.fallbacks) == 0 {
		return nil
	}
	queries := buildFallbackQueries(q)
	if len(queries) == 0 {
		return nil
	}

	fbCtx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()

	// Run all fallback queries concurrently against the first finder that returns results,
	// preserving priority order (ISBN match -> Title+Author -> Title).
	for _, finder := range s.fallbacks {
		perQuery := make([][]string, len(queries))
		var wg sync.WaitGroup
		for i, sq := range queries {
			wg.Add(1)
			go func(idx int, queryStr string) {
				defer wg.Done()
				ids, err := finder.FindBookIDs(fbCtx, queryStr, limit)
				if err != nil {
					log.Printf("fallback %s failed: %v", finder.Name(), err)
					return
				}
				perQuery[idx] = ids
			}(i, sq)
		}
		wg.Wait()

		var merged []string
		seen := map[string]bool{}
		for _, ids := range perQuery {
			for _, id := range ids {
				if !seen[id] {
					seen[id] = true
					merged = append(merged, id)
					if limit > 0 && len(merged) >= limit {
						return merged
					}
				}
			}
		}
		if len(merged) > 0 {
			return merged
		}
		log.Printf("fallback %s returned 0 book ids", finder.Name())
	}
	return nil
}

var reNonWord = regexp.MustCompile(`[\p{P}\p{S}\s]+`)

func normalizeForTitleMatch(s string) string {
	return strings.ToLower(reNonWord.ReplaceAllString(s, ""))
}

func hasTitleMatch(items []v2Book, wantTitle string) bool {
	want := normalizeForTitleMatch(wantTitle)
	if want == "" {
		return len(items) > 0
	}
	for _, item := range items {
		got := normalizeForTitleMatch(item.Title)
		if got == "" {
			continue
		}
		if strings.Contains(got, want) || strings.Contains(want, got) {
			return true
		}
	}
	return false
}
