package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMapV3Book_Ebook(t *testing.T) {
	raw := `{
	  "data": {
	    "type": "books",
	    "id": "210394825000101",
	    "attributes": {
	      "title": "Node.js Fullstack 原理與實務【第四版】",
	      "subtitle": "雲端技術與軟體思惟",
	      "cover": {
	        "large": {"href": "https://cdn.readmoo.com/cover/ll/jhhaqgh_460x580.jpg", "meta": {"width": 460}}
	      },
	      "author": "Jollen",
	      "description": "<p>第一段內容<br />第二行</p><p>第二段 &amp; 結尾</p>",
	      "isbn": "978-626-998330-8",
	      "language": "chi",
	      "main_subject": "程式設計",
	      "product_type": "book",
	      "publication_date": null,
	      "available_at": "2025-06-17T16:00:00Z",
	      "urls": {"webpage": "https://readmoo.com/book/210394825000101"},
	      "count": {"unit": "pages", "amount": 320},
	      "aggregate_rating": {"rating_value": 4.8, "rating_count": 42}
	    },
	    "relationships": {
	      "publisher": {"data": {"type": "publishers", "id": "8977"}},
	      "top_main_category": {"data": {"type": "categories", "id": "7"}},
	      "categories": {"data": [{"type": "categories", "id": "166"}]},
	      "contributors": {"data": [{"type": "contributors", "id": "7073", "meta": {"role": "A01"}}]}
	    }
	  },
	  "included": [
	    {"type": "publishers", "id": "8977", "attributes": {"name": "仕橙研策"}},
	    {"type": "categories", "id": "166", "attributes": {"name": "網路\\程式設計"}},
	    {"type": "contributors", "id": "7073", "attributes": {"name": "Jollen"}}
	  ]
	}`

	var resp v3BookResponse
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	got := mapV3Book(resp.Data, resp.Included)

	if got.ProviderID != "210394825000101" {
		t.Errorf("ProviderID = %q", got.ProviderID)
	}
	if got.MediaType != "book" {
		t.Errorf("MediaType = %q, want book", got.MediaType)
	}
	if got.ISBN13 != "9786269983308" {
		t.Errorf("ISBN13 = %q", got.ISBN13)
	}
	if got.Publisher != "仕橙研策" {
		t.Errorf("Publisher = %q", got.Publisher)
	}
	if got.LanguageCode != "zh" {
		t.Errorf("LanguageCode = %q, want zh", got.LanguageCode)
	}
	if got.PublishedYear != "2025" || got.PublishedDate != "2025-06-18" {
		t.Errorf("Published = %q / %q", got.PublishedYear, got.PublishedDate)
	}
	if got.Pages != 320 {
		t.Errorf("Pages = %d, want 320", got.Pages)
	}
	if got.Rating == nil || *got.Rating != 4.8 || got.RatingCount == nil || *got.RatingCount != 42 {
		t.Errorf("Rating = %v / %v", got.Rating, got.RatingCount)
	}
	if !strings.Contains(got.Description, "第一段內容\n第二行") || !strings.Contains(got.Description, "第二段 & 結尾") {
		t.Errorf("Description = %q", got.Description)
	}
	if len(got.Genres) != 2 || got.Genres[0] != "網路" || got.Genres[1] != "程式設計" {
		t.Errorf("Genres = %v", got.Genres)
	}
}

func TestMapV3Book_AudiobookAndComic(t *testing.T) {
	audioRaw := `{
	  "data": {
	    "type": "books",
	    "id": "290397993000101",
	    "attributes": {
	      "title": "【有声书】背着天空旅行",
	      "language": "chn",
	      "product_type": "audiobook",
	      "publication_date": "2025-07-03T16:00:00Z",
	      "count": {"unit": "seconds", "amount": 5350}
	    },
	    "relationships": {
	      "contributors": {"data": [
	        {"type": "contributors", "id": "1", "meta": {"role": "A01"}},
	        {"type": "contributors", "id": "2", "meta": {"role": "E07"}}
	      ]}
	    }
	  },
	  "included": [
	    {"type": "contributors", "id": "1", "attributes": {"name": "谭锦霞"}},
	    {"type": "contributors", "id": "2", "attributes": {"name": "伴鹤行"}}
	  ]
	}`
	var resp v3BookResponse
	if err := json.Unmarshal([]byte(audioRaw), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	got := mapV3Book(resp.Data, resp.Included)
	if got.MediaType != "audiobook" {
		t.Errorf("MediaType = %q, want audiobook", got.MediaType)
	}
	if got.Duration != 5350 {
		t.Errorf("Duration = %d, want 5350", got.Duration)
	}
	if len(got.Authors) != 1 || got.Authors[0] != "谭锦霞" {
		t.Errorf("Authors = %v", got.Authors)
	}
	if len(got.Narrators) != 1 || got.Narrators[0] != "伴鹤行" {
		t.Errorf("Narrators = %v", got.Narrators)
	}

	comicRaw := `{
	  "data": {
	    "type": "books",
	    "id": "210176828000101",
	    "attributes": {"title": "進擊的巨人 (32)", "product_type": "book"},
	    "relationships": {"top_main_category": {"data": {"type": "categories", "id": "111"}}}
	  }
	}`
	var comicResp v3BookResponse
	if err := json.Unmarshal([]byte(comicRaw), &comicResp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	comic := mapV3Book(comicResp.Data, comicResp.Included)
	if comic.MediaType != "comic" {
		t.Errorf("comic MediaType = %q, want comic", comic.MediaType)
	}
}

func TestHTTPContract(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v2/books":
			kw := r.URL.Query().Get("keyword")
			if kw == "rate-limit" {
				w.Header().Set("Retry-After", "12")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			if kw == "三體" {
				_, _ = w.Write([]byte(`{"total":1,"data":[{"id":"210326890000101","type":"book","title":"寫給地球人的《三體》說明書","author":"齊銳","publisher":"楓樹林"}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"total":0,"data":[]}`))
		case r.URL.Path == "/store/v3/books/210326890000101":
			_, _ = w.Write([]byte(`{"data":{"id":"210326890000101","type":"books","attributes":{"title":"寫給地球人的《三體》說明書","author":"齊銳","product_type":"book","language":"chi","isbn":"9786267452387","in_installment":true}}}`))
		case r.URL.Path == "/store/v3/books/210326890000101/installments":
			_, _ = w.Write([]byte(`{"data":[{"id":"931","attributes":{"title":"三體解讀系列","total":3},"relationships":{"books":{"data":[{"id":"999"},{"id":"210326890000101"},{"id":"111"}]}}}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"errors":[{"status":"404"}]}`))
		}
	}))
	defer upstream.Close()

	src := &readmooSource{
		apiBase:   upstream.URL,
		clientID:  "test-client",
		userAgent: "test-agent",
		client:    upstream.Client(),
	}
	handler := newHandler(src)

	// 1. /provider/info
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/provider/info", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/provider/info status = %d", rec.Code)
	}

	// 2. /search missing query -> 400
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/search", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("/search empty status = %d, want 400", rec.Code)
	}

	// 3. /search hit
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/search?query=%E4%B8%89%E9%AB%94&limit=3", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/search hit status = %d", rec.Code)
	}
	var searchOut struct {
		Matches []BookMetadata `json:"matches"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &searchOut); err != nil {
		t.Fatalf("decode search: %v", err)
	}
	if len(searchOut.Matches) != 1 || searchOut.Matches[0].ISBN13 != "9786267452387" {
		t.Fatalf("unexpected matches: %+v", searchOut.Matches)
	}
	if len(searchOut.Matches[0].Series) != 1 || searchOut.Matches[0].Series[0].Series != "三體解讀系列" || searchOut.Matches[0].Series[0].Sequence != "2" {
		t.Fatalf("unexpected series: %+v", searchOut.Matches[0].Series)
	}

	// 4. /search 429 passthrough
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/search?query=rate-limit", nil))
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "12" {
		t.Fatalf("429 check failed: status=%d retry=%q", rec.Code, rec.Header().Get("Retry-After"))
	}

	// 5. /search direct Readmoo URL & 15-digit ID (works for suspended/off-shelf books)
	for _, direct := range []string{
		"210326890000101",
		"https://readmoo.com/book/210326890000101?ref=search",
		"readmoo.com/book/210326890000101",
	} {
		rec = httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/search", nil)
		q := req.URL.Query()
		q.Set("query", direct)
		req.URL.RawQuery = q.Encode()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("direct search %q status = %d", direct, rec.Code)
		}
		var out struct {
			Matches []BookMetadata `json:"matches"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode direct search: %v", err)
		}
		if len(out.Matches) != 1 || out.Matches[0].ProviderID != "210326890000101" {
			t.Fatalf("direct search %q unexpected matches: %+v", direct, out.Matches)
		}
	}
	if id := extractDirectBookID("9786269501946"); id != "" {
		t.Fatalf("ISBN-13 should not match Readmoo ID, got %q", id)
	}

	// 5b. /search direct 15-digit Readmoo ID in isbn param (bypasses BookOrbit's title filter)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/search?isbn=210326890000101", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("direct isbn-id search status = %d", rec.Code)
	}
	var isbnDirectOut struct {
		Matches []BookMetadata `json:"matches"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &isbnDirectOut); err != nil {
		t.Fatalf("decode direct isbn-id search: %v", err)
	}
	if len(isbnDirectOut.Matches) != 1 || isbnDirectOut.Matches[0].ProviderID != "210326890000101" {
		t.Fatalf("direct isbn-id unexpected matches: %+v", isbnDirectOut.Matches)
	}

	// 6. /book/{id} hit and 404
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/book/210326890000101", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/book hit status = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/book/conformance-unknown-id", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("/book unknown status = %d, want 404", rec.Code)
	}
}

func TestSuspendedBookFallbackViaSearXNGHTML(t *testing.T) {
	// Mock SearXNG where JSON returns 403 (default settings.yml) and HTML returns the suspended book link.
	searx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("format") == "json" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<article><a href="https://readmoo.com/book/210202700000101">無名之子 - Readmoo</a></article>`))
	}))
	defer searx.Close()

	// Mock Readmoo where v2 search hides suspended book 210202700000101, but v3 detail returns it.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v2/books":
			if r.URL.Query().Get("keyword") == "9786269501946" {
				_, _ = w.Write([]byte(`{"total":0,"data":[]}`))
				return
			}
			_, _ = w.Write([]byte(`{"total":1,"data":[{"id":"210276563000101","type":"book","title":"迷霧之子：謎金","author":"布蘭登．山德森"}]}`))
		case "/store/v3/books/210202700000101":
			_, _ = w.Write([]byte(`{"data":{"id":"210202700000101","type":"books","attributes":{"title":"無名之子","author":"布蘭登．山德森","isbn":"9786269501946","product_type":"book","language":"chi"}}}`))
		case "/store/v3/books/210276563000101":
			_, _ = w.Write([]byte(`{"data":{"id":"210276563000101","type":"books","attributes":{"title":"迷霧之子：謎金","author":"布蘭登．山德森","product_type":"book","language":"chi"}}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	src := &readmooSource{
		apiBase:   upstream.URL,
		clientID:  "test",
		userAgent: "test",
		client:    upstream.Client(),
		fallbacks: []fallbackFinder{
			&searxngFinder{baseURL: searx.URL, client: searx.Client()},
		},
	}
	handler := newHandler(src)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/search?query=%E7%84%A1%E5%90%8D%E4%B9%8B%E5%AD%90&isbn=9786269501946&limit=5", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Matches []BookMetadata `json:"matches"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Matches) == 0 || out.Matches[0].ProviderID != "210202700000101" || out.Matches[0].Title != "無名之子" {
		t.Fatalf("expected suspended book 無名之子 first, got %+v", out.Matches)
	}
}
