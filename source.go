package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultAPIBase  = "https://api.readmoo.com"
	defaultClientID = "76a95762391761d9aa4ca7b4e39dcb8e"
	defaultUA       = "Mozilla/5.0 (compatible; BookOrbitReadmooProvider/" + version + ")"
	maxHydrateCount = 10
	maxDescRunes    = 50000
	comicTopCatID   = "111"
)

// BookMetadata follows the BookOrbit / book-metadata-provider contract.
type BookMetadata struct {
	ProviderID    string   `json:"providerId"`
	MediaType     string   `json:"mediaType,omitempty"`
	Title         string   `json:"title"`
	Subtitle      string   `json:"subtitle,omitempty"`
	Authors       []string `json:"authors,omitempty"`
	Narrators     []string `json:"narrators,omitempty"`
	Publisher     string   `json:"publisher,omitempty"`
	PublishedYear string   `json:"publishedYear,omitempty"`
	PublishedDate string   `json:"publishedDate,omitempty"`
	Description   string   `json:"description,omitempty"`
	Cover         string   `json:"cover,omitempty"`
	CoverWidth    int      `json:"coverWidth,omitempty"`
	CoverHeight   int      `json:"coverHeight,omitempty"`
	ISBN13        string   `json:"isbn13,omitempty"`
	ISBN10        string   `json:"isbn10,omitempty"`
	Genres        []string `json:"genres,omitempty"`
	Series        []Series `json:"series,omitempty"`
	LanguageCode  string   `json:"languageCode,omitempty"`
	Pages         int      `json:"pages,omitempty"`
	Duration      int      `json:"duration,omitempty"`

	Rating      *float64 `json:"rating,omitempty"`
	RatingCount *int     `json:"ratingCount,omitempty"`
	URL         string   `json:"url,omitempty"`
}

type Series struct {
	Series   string `json:"series"`
	Sequence string `json:"sequence,omitempty"`
}

type Query struct {
	Title, Author, ISBN, MediaType string
	Limit                          int
}

type RateLimitedError struct {
	RetryAfterSeconds int
}

func (e *RateLimitedError) Error() string {
	return fmt.Sprintf("rate limited for %ds", e.RetryAfterSeconds)
}

type Source interface {
	Search(ctx context.Context, q Query) ([]BookMetadata, error)
	Lookup(ctx context.Context, id string) (*BookMetadata, error)
}

type readmooSource struct {
	apiBase     string
	clientID    string
	userAgent   string
	client      *http.Client
	minInterval time.Duration
	fallbacks   []fallbackFinder

	paceMu   sync.Mutex
	lastCall time.Time
}

func newReadmooSourceFromEnv() *readmooSource {
	apiBase := strings.TrimRight(os.Getenv("READMOO_API_BASE"), "/")
	if apiBase == "" {
		apiBase = defaultAPIBase
	}
	clientID := strings.TrimSpace(os.Getenv("READMOO_CLIENT_ID"))
	if clientID == "" {
		clientID = defaultClientID
	}
	minInterval := 150 * time.Millisecond
	if raw := strings.TrimSpace(os.Getenv("MIN_INTERVAL_MS")); raw != "" {
		if ms, err := strconv.Atoi(raw); err == nil && ms >= 0 {
			minInterval = time.Duration(ms) * time.Millisecond
		}
	}
	return &readmooSource{
		apiBase:     apiBase,
		clientID:    clientID,
		userAgent:   defaultUA,
		minInterval: minInterval,
		fallbacks:   newFallbackFindersFromEnv(),
		client: &http.Client{
			Timeout: 12 * time.Second,
		},
	}
}

func (s *readmooSource) waitPace(ctx context.Context) error {
	if s.minInterval <= 0 {
		return nil
	}
	s.paceMu.Lock()
	now := time.Now()
	wait := s.minInterval - now.Sub(s.lastCall)
	if wait > 0 {
		s.lastCall = now.Add(wait)
	} else {
		s.lastCall = now
	}
	s.paceMu.Unlock()

	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (s *readmooSource) doGet(ctx context.Context, endpoint string) (int, []byte, http.Header, error) {
	if err := s.waitPace(ctx); err != nil {
		return 0, nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("User-Agent", s.userAgent)
	req.Header.Set("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return resp.StatusCode, nil, resp.Header, err
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		retry := 5
		if raw := resp.Header.Get("Retry-After"); raw != "" {
			if sec, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && sec > 0 {
				retry = sec
			}
		}
		return resp.StatusCode, body, resp.Header, &RateLimitedError{RetryAfterSeconds: retry}
	}
	return resp.StatusCode, body, resp.Header, nil
}

// --- Readmoo API v2 Search Models ---

type v2SearchResponse struct {
	Total int      `json:"total"`
	Data  []v2Book `json:"data"`
}

type v2Book struct {
	ID               string `json:"id"`
	Type             string `json:"type"`
	Title            string `json:"title"`
	Author           string `json:"author"`
	Publisher        string `json:"publisher"`
	ShortDescription string `json:"short_description"`
	PublicationDate  string `json:"publication_date"`
	Covers           struct {
		Small  string `json:"small"`
		Medium string `json:"medium"`
		Large  string `json:"large"`
	} `json:"covers"`
	Rendition struct {
		Layout string `json:"layout"`
	} `json:"rendition"`
	Rating       json.RawMessage `json:"rating"`
	Contributors []struct {
		Type string `json:"type"`
		Name string `json:"name"`
	} `json:"contributors"`
}

// --- Readmoo API v3 Detail Models ---

type v3BookResponse struct {
	Data     *v3BookData  `json:"data"`
	Included []v3Included `json:"included"`
}

type v3BookData struct {
	ID            string          `json:"id"`
	Type          string          `json:"type"`
	Attributes    v3BookAttrs     `json:"attributes"`
	Relationships v3Relationships `json:"relationships"`
}

type v3CoverVariant struct {
	Href string `json:"href"`
	Meta struct {
		Width  int `json:"width"`
		Height int `json:"height"`
	} `json:"meta"`
}

type v3BookAttrs struct {
	Title            string `json:"title"`
	Subtitle         string `json:"subtitle"`
	Author           string `json:"author"`
	ShortDescription string `json:"short_description"`
	Description      string `json:"description"`
	ISBN             string `json:"isbn"`
	Language         string `json:"language"`
	MainSubject      string `json:"main_subject"`
	ProductType      string `json:"product_type"`
	PublicationDate  string `json:"publication_date"`
	AvailableAt      string `json:"available_at"`
	Cover            struct {
		Small  v3CoverVariant `json:"small"`
		Medium v3CoverVariant `json:"medium"`
		Large  v3CoverVariant `json:"large"`
	} `json:"cover"`
	URLs struct {
		Webpage string `json:"webpage"`
	} `json:"urls"`
	Epub struct {
		Rendition struct {
			Layout string `json:"layout"`
		} `json:"rendition"`
	} `json:"epub"`
	Count *struct {
		Unit   string `json:"unit"`
		Amount int    `json:"amount"`
	} `json:"count"`
	AggregateRating *struct {
		RatingValue float64 `json:"rating_value"`
		RatingCount int     `json:"rating_count"`
	} `json:"aggregate_rating"`
	InInstallment bool `json:"in_installment"`
}

type v3RelRef struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Meta struct {
		Role        string `json:"role"`
		Description string `json:"description"`
	} `json:"meta"`
}

type v3Relationships struct {
	Publisher struct {
		Data *v3RelRef `json:"data"`
	} `json:"publisher"`
	TopMainCategory struct {
		Data *v3RelRef `json:"data"`
	} `json:"top_main_category"`
	Categories struct {
		Data []v3RelRef `json:"data"`
	} `json:"categories"`
	Contributors struct {
		Data []v3RelRef `json:"data"`
	} `json:"contributors"`
}

type v3Included struct {
	Type       string `json:"type"`
	ID         string `json:"id"`
	Attributes struct {
		Name string `json:"name"`
	} `json:"attributes"`
}

type v3InstallmentsResponse struct {
	Data []struct {
		ID         string `json:"id"`
		Attributes struct {
			Title string `json:"title"`
			Total int    `json:"total"`
		} `json:"attributes"`
		Relationships struct {
			Books struct {
				Data []struct {
					ID string `json:"id"`
				} `json:"data"`
			} `json:"books"`
		} `json:"relationships"`
	} `json:"data"`
}

func (s *readmooSource) Search(ctx context.Context, q Query) ([]BookMetadata, error) {
	directID := extractDirectBookID(q.Title)
	if directID == "" {
		directID = extractDirectBookID(q.ISBN)
	}
	if directID != "" {
		book, err := s.Lookup(ctx, directID)
		if err != nil {
			return nil, err
		}
		if book == nil {
			return []BookMetadata{}, nil
		}
		return []BookMetadata{*book}, nil
	}

	keywords := buildSearchKeywords(q)
	if len(keywords) == 0 {
		return []BookMetadata{}, nil
	}

	limit := q.Limit
	if limit <= 0 {
		limit = 5
	}
	if limit > 50 {
		limit = 50
	}

	var (
		items      []v2Book
		isbnMissed bool
		cleanedISBN = cleanISBN(q.ISBN)
	)
	for i, kw := range keywords {
		found, err := s.searchV2(ctx, kw, limit)
		if err != nil {
			return nil, err
		}
		if len(found) > 0 {
			items = found
			break
		}
		if i == 0 && cleanedISBN != "" && kw == cleanedISBN {
			isbnMissed = true
		}
	}

	// If Readmoo's store search missed (e.g. a suspended / 銷售結束 book), optionally discover
	// Readmoo book IDs via configured external search fallback (SearXNG / Tavily / Brave)
	// and hydrate them through Readmoo's official v3 detail endpoint.
	var fallbackBooks []BookMetadata
	needFallback := len(s.fallbacks) > 0 && (isbnMissed || len(items) == 0 || (q.Title != "" && !hasTitleMatch(items, q.Title)))
	if needFallback {
		fbIDs := s.searchFallbackIDs(ctx, q, min(limit, 5))
		existing := map[string]bool{}
		for _, it := range items {
			existing[strings.TrimSpace(it.ID)] = true
		}
		for _, id := range fbIDs {
			if existing[id] {
				continue
			}
			book, err := s.Lookup(ctx, id)
			if err != nil {
				var limited *RateLimitedError
				if errors.As(err, &limited) {
					return nil, limited
				}
				continue
			}
			if book != nil && book.ProviderID != "" && book.Title != "" {
				fallbackBooks = append(fallbackBooks, *book)
				existing[book.ProviderID] = true
			}
		}
		if cleanedISBN != "" && len(fallbackBooks) > 1 {
			sort.SliceStable(fallbackBooks, func(i, j int) bool {
				mi := fallbackBooks[i].ISBN13 == cleanedISBN || fallbackBooks[i].ISBN10 == cleanedISBN
				mj := fallbackBooks[j].ISBN13 == cleanedISBN || fallbackBooks[j].ISBN10 == cleanedISBN
				return mi && !mj
			})
		}
	}

	if len(items) == 0 && len(fallbackBooks) == 0 {
		return []BookMetadata{}, nil
	}

	// If fallback already found an exact ISBN match (e.g. a suspended book), return fallback
	// results immediately without spending extra time hydrating unrelated v2 matches.
	if cleanedISBN != "" && len(fallbackBooks) > 0 {
		if fallbackBooks[0].ISBN13 == cleanedISBN || fallbackBooks[0].ISBN10 == cleanedISBN {
			return fallbackBooks, nil
		}
	}

	if len(items) > limit {
		items = items[:limit]
	}

	hydrateN := len(items)
	if hydrateN > maxHydrateCount {
		hydrateN = maxHydrateCount
	}

	results := make([]BookMetadata, len(items))
	var (
		wg          sync.WaitGroup
		rateErrMu   sync.Mutex
		rateErr     *RateLimitedError
		sem         = make(chan struct{}, 3)
	)

	for i := 0; i < hydrateN; i++ {
		wg.Add(1)
		go func(idx int, item v2Book) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results[idx] = mapV2Book(item)
				return
			}

			detailed, err := s.Lookup(ctx, item.ID)
			if err != nil {
				var limited *RateLimitedError
				if errors.As(err, &limited) {
					rateErrMu.Lock()
					if rateErr == nil {
						rateErr = limited
					}
					rateErrMu.Unlock()
				}
				results[idx] = mapV2Book(item)
				return
			}
			if detailed != nil {
				results[idx] = *detailed
			} else {
				results[idx] = mapV2Book(item)
			}
		}(i, items[i])
	}

	for i := hydrateN; i < len(items); i++ {
		results[i] = mapV2Book(items[i])
	}
	wg.Wait()

	if rateErr != nil {
		return nil, rateErr
	}

	// Filter out any malformed records missing required fields, putting fallback matches first.
	clean := make([]BookMetadata, 0, len(fallbackBooks)+len(results))
	seenOut := map[string]bool{}
	for _, r := range fallbackBooks {
		if r.ProviderID != "" && r.Title != "" && !seenOut[r.ProviderID] {
			seenOut[r.ProviderID] = true
			clean = append(clean, r)
		}
	}
	for _, r := range results {
		if r.ProviderID != "" && r.Title != "" && !seenOut[r.ProviderID] {
			seenOut[r.ProviderID] = true
			clean = append(clean, r)
		}
	}
	if len(clean) > limit {
		clean = clean[:limit]
	}

	// Prefer records matching the requested mediaType while keeping Readmoo's relevance order.
	if q.MediaType != "" {
		want := strings.ToLower(q.MediaType)
		sort.SliceStable(clean, func(i, j int) bool {
			return (clean[i].MediaType == want) && (clean[j].MediaType != want)
		})
	}

	return clean, nil
}

func (s *readmooSource) searchV2(ctx context.Context, keyword string, count int) ([]v2Book, error) {
	params := url.Values{}
	params.Set("keyword", keyword)
	params.Set("count", strconv.Itoa(count))
	params.Set("client_id", s.clientID)

	endpoint := s.apiBase + "/v2/books?" + params.Encode()
	status, body, _, err := s.doGet(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("readmoo v2 search returned HTTP %d", status)
	}

	var payload v2SearchResponse
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decode readmoo v2 search: %w", err)
	}
	return payload.Data, nil
}

func (s *readmooSource) Lookup(ctx context.Context, id string) (*BookMetadata, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, nil
	}

	params := url.Values{}
	params.Set("include", "publisher,contributors,categories")
	params.Set("client_id", s.clientID)

	endpoint := fmt.Sprintf("%s/store/v3/books/%s?%s", s.apiBase, url.PathEscape(id), params.Encode())
	status, body, _, err := s.doGet(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, nil
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("readmoo v3 lookup returned HTTP %d", status)
	}

	var payload v3BookResponse
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decode readmoo v3 book: %w", err)
	}
	if payload.Data == nil || payload.Data.ID == "" {
		return nil, nil
	}

	meta := mapV3Book(payload.Data, payload.Included)
	if payload.Data.Attributes.InInstallment {
		series, err := s.fetchInstallments(ctx, payload.Data.ID)
		if err != nil {
			var limited *RateLimitedError
			if errors.As(err, &limited) {
				return nil, limited
			}
		} else if len(series) > 0 {
			meta.Series = series
		}
	}
	return &meta, nil
}

func (s *readmooSource) fetchInstallments(ctx context.Context, bookID string) ([]Series, error) {
	params := url.Values{}
	params.Set("client_id", s.clientID)

	endpoint := fmt.Sprintf("%s/store/v3/books/%s/installments?%s", s.apiBase, url.PathEscape(bookID), params.Encode())
	status, body, _, err := s.doGet(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, nil
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("readmoo v3 installments returned HTTP %d", status)
	}

	var payload v3InstallmentsResponse
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decode readmoo v3 installments: %w", err)
	}

	var out []Series
	seen := map[string]bool{}
	for _, inst := range payload.Data {
		name := strings.TrimSpace(inst.Attributes.Title)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true

		// Readmoo orders installment books newest-first (last volume at index 0, first volume at the end).
		var seq string
		books := inst.Relationships.Books.Data
		for idx, b := range books {
			if strings.TrimSpace(b.ID) == bookID {
				seq = strconv.Itoa(len(books) - idx)
				break
			}
		}
		out = append(out, Series{
			Series:   name,
			Sequence: seq,
		})
	}
	return out, nil
}

func buildSearchKeywords(q Query) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}

	if isbn := cleanISBN(q.ISBN); isbn != "" {
		add(isbn)
	}
	if q.Title != "" && q.Author != "" {
		add(q.Title + " " + q.Author)
	}
	if q.Title != "" {
		add(q.Title)
	}
	return out
}

func mapV2Book(b v2Book) BookMetadata {
	var authors, narrators []string
	for _, c := range b.Contributors {
		name := strings.TrimSpace(c.Name)
		if name == "" {
			continue
		}
		if c.Type == "E07" {
			narrators = appendUnique(narrators, name)
		} else if c.Type == "A01" || c.Type == "" {
			authors = appendUnique(authors, name)
		}
	}
	if len(authors) == 0 && strings.TrimSpace(b.Author) != "" {
		authors = splitNames(b.Author)
	}

	cover := firstNonEmpty(b.Covers.Large, b.Covers.Medium, b.Covers.Small)
	year, date := parseDate(b.PublicationDate)

	mediaType := "book"
	if strings.HasPrefix(b.ID, "29") {
		mediaType = "audiobook"
	}

	meta := BookMetadata{
		ProviderID:    strings.TrimSpace(b.ID),
		MediaType:     mediaType,
		Title:         strings.TrimSpace(b.Title),
		Authors:       authors,
		Narrators:     narrators,
		Publisher:     strings.TrimSpace(b.Publisher),
		PublishedYear: year,
		PublishedDate: date,
		Description:   truncateRunes(cleanPlainText(b.ShortDescription), maxDescRunes),
		Cover:         cover,
		URL:           "https://readmoo.com/book/" + strings.TrimSpace(b.ID),
	}

	if rating := parseRawRating(b.Rating); rating > 0 && rating <= 5 {
		meta.Rating = &rating
	}
	return meta
}

func mapV3Book(data *v3BookData, included []v3Included) BookMetadata {
	attrs := data.Attributes

	publishers := map[string]string{}
	categories := map[string]string{}
	contributors := map[string]string{}
	for _, inc := range included {
		name := strings.TrimSpace(inc.Attributes.Name)
		if name == "" {
			continue
		}
		switch inc.Type {
		case "publishers":
			publishers[inc.ID] = name
		case "categories":
			categories[inc.ID] = name
		case "contributors":
			contributors[inc.ID] = name
		}
	}

	var authors, narrators, fallbackContributors []string
	for _, ref := range data.Relationships.Contributors.Data {
		name := contributors[ref.ID]
		if name == "" {
			continue
		}
		switch ref.Meta.Role {
		case "E07":
			narrators = appendUnique(narrators, name)
		case "A01":
			authors = appendUnique(authors, name)
		default:
			if ref.Meta.Role != "B06" { // exclude translator from primary authors if A01 exists
				fallbackContributors = appendUnique(fallbackContributors, name)
			}
		}
	}
	if len(authors) == 0 {
		if len(fallbackContributors) > 0 {
			authors = fallbackContributors
		} else if strings.TrimSpace(attrs.Author) != "" {
			authors = splitNames(attrs.Author)
		}
	}

	var publisher string
	if data.Relationships.Publisher.Data != nil {
		publisher = publishers[data.Relationships.Publisher.Data.ID]
	}

	var genres []string
	for _, ref := range data.Relationships.Categories.Data {
		if name := categories[ref.ID]; name != "" {
			for _, part := range splitCategory(name) {
				genres = appendUnique(genres, part)
			}
		}
	}
	if attrs.MainSubject != "" {
		for _, part := range splitCategory(attrs.MainSubject) {
			genres = appendUnique(genres, part)
		}
	}

	cover, coverWidth, coverHeight := pickV3Cover(attrs.Cover.Large, attrs.Cover.Medium, attrs.Cover.Small)

	rawDate := firstNonEmpty(attrs.PublicationDate, attrs.AvailableAt)
	year, date := parseDate(rawDate)

	desc := htmlToPlainText(attrs.Description)
	if desc == "" {
		desc = cleanPlainText(attrs.ShortDescription)
	}
	desc = truncateRunes(desc, maxDescRunes)

	mediaType := detectMediaType(data)

	isbn13, isbn10 := splitISBN(attrs.ISBN)

	bookURL := strings.TrimSpace(attrs.URLs.Webpage)
	if !strings.HasPrefix(bookURL, "http://") && !strings.HasPrefix(bookURL, "https://") {
		bookURL = "https://readmoo.com/book/" + strings.TrimSpace(data.ID)
	}

	meta := BookMetadata{
		ProviderID:    strings.TrimSpace(data.ID),
		MediaType:     mediaType,
		Title:         strings.TrimSpace(attrs.Title),
		Subtitle:      strings.TrimSpace(attrs.Subtitle),
		Authors:       authors,
		Narrators:     narrators,
		Publisher:     publisher,
		PublishedYear: year,
		PublishedDate: date,
		Description:   desc,
		Cover:         cover,
		CoverWidth:    coverWidth,
		CoverHeight:   coverHeight,
		ISBN13:        isbn13,
		ISBN10:        isbn10,
		Genres:        genres,
		LanguageCode:  normalizeLanguage(attrs.Language),
		URL:           bookURL,
	}

	if attrs.Count != nil && attrs.Count.Amount > 0 {
		switch strings.ToLower(attrs.Count.Unit) {
		case "pages":
			meta.Pages = attrs.Count.Amount
		case "seconds":
			meta.Duration = attrs.Count.Amount
		}
	}

	if attrs.AggregateRating != nil && attrs.AggregateRating.RatingCount > 0 && attrs.AggregateRating.RatingValue > 0 {
		rv := attrs.AggregateRating.RatingValue
		if rv > 5 {
			rv = 5
		}
		rc := attrs.AggregateRating.RatingCount
		meta.Rating = &rv
		meta.RatingCount = &rc
	}

	return meta
}

func detectMediaType(data *v3BookData) string {
	switch strings.ToLower(strings.TrimSpace(data.Attributes.ProductType)) {
	case "audiobook":
		return "audiobook"
	case "comic", "manga":
		return "comic"
	}
	if data.Relationships.TopMainCategory.Data != nil && data.Relationships.TopMainCategory.Data.ID == comicTopCatID {
		return "comic"
	}
	return "book"
}

func pickV3Cover(variants ...v3CoverVariant) (string, int, int) {
	for _, v := range variants {
		href := strings.TrimSpace(v.Href)
		if strings.HasPrefix(href, "https://") || strings.HasPrefix(href, "http://") {
			return href, v.Meta.Width, v.Meta.Height
		}
	}
	return "", 0, 0
}

func parseDate(raw string) (year, date string) {
	raw = strings.TrimSpace(raw)
	if len(raw) < 4 {
		return "", ""
	}
	// Handle RFC3339 timestamps (e.g. "2024-05-01T16:00:00Z") and YYYY-MM-DD strings.
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		// Readmoo stores Taiwan midnight as previous-day 16:00:00Z (+08:00).
		t = t.In(time.FixedZone("Asia/Taipei", 8*3600))
		return t.Format("2006"), t.Format("2006-01-02")
	}
	if t, err := time.Parse("2006-01-02", raw[:min(10, len(raw))]); err == nil {
		return t.Format("2006"), t.Format("2006-01-02")
	}
	if reFourDigits.MatchString(raw[:4]) {
		return raw[:4], ""
	}
	return "", ""
}

var (
	reFourDigits     = regexp.MustCompile(`^\d{4}$`)
	reReadmooBookURL = regexp.MustCompile(`(?i)^(?:https?://)?(?:(?:www|m)\.)?readmoo\.com/book/(\d+)(?:[/?#].*)?$`)
	reReadmooBookID  = regexp.MustCompile(`^\d{15}$`)
	reBlockEnd       = regexp.MustCompile(`(?i)<\s*(br\s*/?|/\s*p|/\s*div|/\s*li|/\s*h[1-6])\s*>`)
	reHTMLTags       = regexp.MustCompile(`<[^>]+>`)
	reMultiNewline   = regexp.MustCompile(`\n{3,}`)
	reSpaces         = regexp.MustCompile(`[ \t\f\r]+`)
)

func extractDirectBookID(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if m := reReadmooBookURL.FindStringSubmatch(s); len(m) == 2 {
		return m[1]
	}
	if reReadmooBookID.MatchString(s) {
		return s
	}
	return ""
}

func htmlToPlainText(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	s := reBlockEnd.ReplaceAllString(raw, "\n")
	s = reHTMLTags.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	return cleanPlainText(s)
}

func cleanPlainText(raw string) string {
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.ReplaceAll(s, "\u00a0", " ")
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimSpace(reSpaces.ReplaceAllString(line, " "))
	}
	s = strings.Join(lines, "\n")
	s = reMultiNewline.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}

func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}

func cleanISBN(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(raw) {
		if (r >= '0' && r <= '9') || r == 'X' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func splitISBN(raw string) (isbn13, isbn10 string) {
	cleaned := cleanISBN(raw)
	switch len(cleaned) {
	case 13:
		return cleaned, ""
	case 10:
		return "", cleaned
	default:
		return "", ""
	}
}

func normalizeLanguage(raw string) string {
	code := strings.ToLower(strings.TrimSpace(raw))
	switch code {
	case "chi", "zho", "chn", "cmn", "zh", "zh-tw", "zh-hant", "zh-cn", "zh-hans":
		return "zh"
	case "eng", "en":
		return "en"
	case "jpn", "ja":
		return "ja"
	case "kor", "ko":
		return "ko"
	case "fre", "fra", "fr":
		return "fr"
	case "ger", "deu", "de":
		return "de"
	case "spa", "es":
		return "es"
	case "ita", "it":
		return "it"
	case "rus", "ru":
		return "ru"
	case "por", "pt":
		return "pt"
	default:
		if len(code) == 2 {
			return code
		}
		return ""
	}
}

func splitCategory(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '\\' || r == '/' || r == '＞' || r == '>'
	})
	var out []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func splitNames(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '、' || r == '，' || r == ','
	})
	var out []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = appendUnique(out, p)
		}
	}
	return out
}

func appendUnique(slice []string, value string) []string {
	for _, existing := range slice {
		if existing == value {
			return slice
		}
	}
	return append(slice, value)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func parseRawRating(raw json.RawMessage) float64 {
	if len(raw) == 0 {
		return 0
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err == nil {
		return f
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
			return f
		}
	}
	return 0
}
