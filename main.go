package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const version = "0.3.0"

func info() map[string]any {
	return map[string]any{
		"name":                   "Readmoo 讀墨",
		"key":                    "readmoo",
		"version":                version,
		"avatarUrl":              "https://cdn.readmoo.com/favicon.ico",
		"color":                  "#00a0e9",
		"mediaTypes":             []string{"book", "comic", "audiobook"},
		"lookup":                 true,
		"searchParams":           []string{"isbn", "limit"},
		"supportedFields": []string{
			"title",
			"subtitle",
			"description",
			"cover",
			"authors",
			"narrators",
			"publisher",
			"isbn",
			"publishedYear",
			"language",
			"pageCount",
			"duration",
			"communityRating",
			"seriesName",
			"seriesIndex",
			"genres",
		},
		"bookUrlTemplate":        "https://readmoo.com/book/{id}",
		"idMaxLength":            32,
		"rateLimit":              map[string]int{"maxConcurrency": 2, "minIntervalMs": 300},
		"coverShape":             "portrait",
		"authenticationRequired": os.Getenv("AUTH_TOKEN") != "",
	}
}

func newHandler(source Source) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "version": version})
	})
	mux.HandleFunc("GET /provider/info", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, info())
	})
	mux.HandleFunc("GET /search", requireAuth(func(w http.ResponseWriter, r *http.Request) {
		handleSearch(w, r, source)
	}))
	mux.HandleFunc("GET /book/{id}", requireAuth(func(w http.ResponseWriter, r *http.Request) {
		handleLookup(w, r, source)
	}))
	return mux
}

func main() {
	source := newReadmooSourceFromEnv()
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           newHandler(source),
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      30 * time.Second,
	}
	log.Printf("bookorbit-readmoo-provider %s listening on :%s", version, port)
	log.Fatal(srv.ListenAndServe())
}

func handleSearch(w http.ResponseWriter, r *http.Request, source Source) {
	q := r.URL.Query()
	query := Query{
		Title:     strings.TrimSpace(q.Get("query")),
		Author:    strings.TrimSpace(q.Get("author")),
		ISBN:      strings.TrimSpace(q.Get("isbn")),
		MediaType: strings.TrimSpace(q.Get("mediaType")),
		Limit:     clamp(q.Get("limit"), 5, 1, 50),
	}
	if query.Title == "" && query.ISBN == "" {
		writeError(w, http.StatusBadRequest, "query is required")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	matches, err := source.Search(ctx, query)
	if err != nil {
		writeSourceError(w, err)
		return
	}
	if matches == nil {
		matches = []BookMetadata{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"matches": matches})
}

func handleLookup(w http.ResponseWriter, r *http.Request, source Source) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusNotFound, "Not found")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	book, err := source.Lookup(ctx, id)
	if err != nil {
		writeSourceError(w, err)
		return
	}
	if book == nil {
		writeError(w, http.StatusNotFound, "Not found")
		return
	}
	writeJSON(w, http.StatusOK, book)
}

func writeSourceError(w http.ResponseWriter, err error) {
	var limited *RateLimitedError
	if errors.As(err, &limited) {
		retryAfter := limited.RetryAfterSeconds
		if retryAfter <= 0 {
			retryAfter = 5
		}
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		writeError(w, http.StatusTooManyRequests, "rate limited")
		return
	}
	log.Printf("source request failed: %v", err)
	writeError(w, http.StatusBadGateway, "source unavailable")
}

func requireAuth(next http.HandlerFunc) http.HandlerFunc {
	token := os.Getenv("AUTH_TOKEN")
	return func(w http.ResponseWriter, r *http.Request) {
		if token != "" && subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte(token)) != 1 {
			writeError(w, http.StatusUnauthorized, "Unauthorized")
			return
		}
		next(w, r)
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func clamp(raw string, fallback, min, max int) int {
	n, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	if n < min {
		return min
	}
	if n > max {
		return max
	}
	return n
}
