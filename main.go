package main

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type server struct {
	rateLimiter *rateLimiterStore
	products    *productStore
}

type requestPayload struct {
	UserID  string          `json:"user_id"`
	Payload json.RawMessage `json:"payload"`
}

type createProductRequest struct {
	Name      string   `json:"name"`
	SKU       string   `json:"sku"`
	ImageURLs []string `json:"image_urls"`
	VideoURLs []string `json:"video_urls"`
}

type appendMediaRequest struct {
	ImageURLs []string `json:"image_urls"`
	VideoURLs []string `json:"video_urls"`
}

func main() {
	s := &server{
		rateLimiter: newRateLimiterStore(5, time.Minute),
		products:    newProductStore(),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/request", s.handleRequest)
	mux.HandleFunc("/stats", s.handleStats)
	mux.HandleFunc("/products", s.handleProducts)
	mux.HandleFunc("/products/", s.handleProductByID)

	addr := ":8080"
	log.Printf("server listening on %s", addr)
	if err := http.ListenAndServe(addr, loggingMiddleware(mux)); err != nil {
		log.Fatalf("server failed: %v", err)
	}
}

func (s *server) handleRequest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}

	var req requestPayload
	if err := decodeJSON(r, &req); err != nil {
		badRequest(w, err.Error())
		return
	}

	if strings.TrimSpace(req.UserID) == "" {
		badRequest(w, "user_id is required and must be non-empty")
		return
	}

	if req.Payload == nil {
		badRequest(w, "payload is required")
		return
	}

	accepted, acceptedCount, rejectedCount := s.rateLimiter.accept(req.UserID)
	if !accepted {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"error":                      "rate limit exceeded: max 5 accepted requests per user per rolling 1-minute window",
			"user_id":                    req.UserID,
			"accepted_in_current_window": acceptedCount,
			"rejected_cumulative":        rejectedCount,
		})
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"message":                    "request accepted",
		"user_id":                    req.UserID,
		"accepted_in_current_window": acceptedCount,
	})
}

func (s *server) handleStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}

	users, totals := s.rateLimiter.stats()
	writeJSON(w, http.StatusOK, map[string]any{
		"window_seconds": 60,
		"users":          users,
		"totals":         totals,
	})
}

func (s *server) handleProducts(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		s.handleCreateProduct(w, r)
	case http.MethodGet:
		s.handleListProducts(w, r)
	default:
		methodNotAllowed(w, http.MethodPost, http.MethodGet)
	}
}

func (s *server) handleProductByID(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/products/")
	if path == "" {
		notFound(w)
		return
	}

	parts := strings.Split(path, "/")
	if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
		notFound(w)
		return
	}

	id, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || id <= 0 {
		notFound(w)
		return
	}

	if len(parts) == 1 {
		if r.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet)
			return
		}
		s.handleGetProduct(w, r, id)
		return
	}

	if len(parts) == 2 && parts[1] == "media" {
		if r.Method != http.MethodPost {
			methodNotAllowed(w, http.MethodPost)
			return
		}
		s.handleAppendMedia(w, r, id)
		return
	}

	notFound(w)
}

func (s *server) handleCreateProduct(w http.ResponseWriter, r *http.Request) {
	var req createProductRequest
	if err := decodeJSON(r, &req); err != nil {
		badRequest(w, err.Error())
		return
	}

	product, err := s.products.create(req.Name, req.SKU, req.ImageURLs, req.VideoURLs)
	if err != nil {
		if errors.Is(err, errDuplicateSKU) {
			writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
			return
		}
		badRequest(w, err.Error())
		return
	}

	writeJSON(w, http.StatusCreated, product)
}

func (s *server) handleListProducts(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, offset, err := parsePagination(q.Get("limit"), q.Get("offset"))
	if err != nil {
		badRequest(w, err.Error())
		return
	}

	items, total := s.products.list(limit, offset)
	writeJSON(w, http.StatusOK, map[string]any{
		"items":  items,
		"limit":  limit,
		"offset": offset,
		"total":  total,
	})
}

func (s *server) handleGetProduct(w http.ResponseWriter, r *http.Request, id int64) {
	product, ok := s.products.get(id)
	if !ok {
		notFound(w)
		return
	}

	writeJSON(w, http.StatusOK, product)
}

func (s *server) handleAppendMedia(w http.ResponseWriter, r *http.Request, id int64) {
	var req appendMediaRequest
	if err := decodeJSON(r, &req); err != nil {
		badRequest(w, err.Error())
		return
	}

	updated, err := s.products.appendMedia(id, req.ImageURLs, req.VideoURLs)
	if err != nil {
		if errors.Is(err, errProductNotFound) {
			notFound(w)
			return
		}
		badRequest(w, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, updated)
}

func parsePagination(limitRaw, offsetRaw string) (int, int, error) {
	const (
		defaultLimit = 20
		maxLimit     = 100
	)

	limit := defaultLimit
	offset := 0
	var err error

	if strings.TrimSpace(limitRaw) != "" {
		limit, err = strconv.Atoi(limitRaw)
		if err != nil || limit <= 0 {
			return 0, 0, errors.New("limit must be a positive integer")
		}
		if limit > maxLimit {
			limit = maxLimit
		}
	}

	if strings.TrimSpace(offsetRaw) != "" {
		offset, err = strconv.Atoi(offsetRaw)
		if err != nil || offset < 0 {
			return 0, 0, errors.New("offset must be a non-negative integer")
		}
	}

	return limit, offset, nil
}

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return errors.New("invalid JSON body")
	}

	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("request body must contain a single JSON value")
	}

	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func methodNotAllowed(w http.ResponseWriter, methods ...string) {
	w.Header().Set("Allow", strings.Join(methods, ", "))
	writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
}

func badRequest(w http.ResponseWriter, message string) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": message})
}

func notFound(w http.ResponseWriter) {
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "resource not found"})
}

func loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start))
	})
}
