package main

import (
	"errors"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	maxURLsPerArray = 20
	maxURLLength    = 2048
)

var (
	errDuplicateSKU    = errors.New("sku already exists")
	errProductNotFound = errors.New("product not found")
)

type productCore struct {
	ID           int64     `json:"id"`
	Name         string    `json:"name"`
	SKU          string    `json:"sku"`
	ImageCount   int       `json:"image_count"`
	VideoCount   int       `json:"video_count"`
	ThumbnailURL string    `json:"thumbnail_url,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

type productMedia struct {
	ImageURLs []string
	VideoURLs []string
}

type productDetail struct {
	ID         int64     `json:"id"`
	Name       string    `json:"name"`
	SKU        string    `json:"sku"`
	ImageURLs  []string  `json:"image_urls"`
	VideoURLs  []string  `json:"video_urls"`
	CreatedAt  time.Time `json:"created_at"`
	ImageCount int       `json:"image_count"`
	VideoCount int       `json:"video_count"`
}

type productListItem struct {
	ID           int64     `json:"id"`
	Name         string    `json:"name"`
	SKU          string    `json:"sku"`
	ImageCount   int       `json:"image_count"`
	VideoCount   int       `json:"video_count"`
	ThumbnailURL string    `json:"thumbnail_url,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

type productStore struct {
	mu       sync.RWMutex
	nextID   int64
	products map[int64]*productCore
	media    map[int64]*productMedia
	skuToID  map[string]int64
	order    []int64
}

func newProductStore() *productStore {
	return &productStore{
		nextID:   1,
		products: make(map[int64]*productCore),
		media:    make(map[int64]*productMedia),
		skuToID:  make(map[string]int64),
		order:    make([]int64, 0),
	}
}

func (s *productStore) create(name, sku string, imageURLs, videoURLs []string) (productDetail, error) {
	name = strings.TrimSpace(name)
	sku = strings.TrimSpace(sku)

	if name == "" {
		return productDetail{}, errors.New("name is required and must be non-empty")
	}
	if sku == "" {
		return productDetail{}, errors.New("sku is required and must be non-empty")
	}
	if err := validateURLs("image_urls", imageURLs); err != nil {
		return productDetail{}, err
	}
	if err := validateURLs("video_urls", videoURLs); err != nil {
		return productDetail{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.skuToID[sku]; exists {
		return productDetail{}, errDuplicateSKU
	}

	id := s.nextID
	s.nextID++

	core := &productCore{
		ID:         id,
		Name:       name,
		SKU:        sku,
		ImageCount: len(imageURLs),
		VideoCount: len(videoURLs),
		CreatedAt:  time.Now().UTC(),
	}
	if len(imageURLs) > 0 {
		core.ThumbnailURL = imageURLs[0]
	}

	media := &productMedia{
		ImageURLs: append([]string(nil), imageURLs...),
		VideoURLs: append([]string(nil), videoURLs...),
	}

	s.products[id] = core
	s.media[id] = media
	s.skuToID[sku] = id
	s.order = append(s.order, id)

	return buildDetail(core, media), nil
}

func (s *productStore) list(limit, offset int) ([]productListItem, int) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	total := len(s.order)
	if offset >= total {
		return []productListItem{}, total
	}

	end := offset + limit
	if end > total {
		end = total
	}

	ids := s.order[offset:end]
	items := make([]productListItem, 0, len(ids))
	for _, id := range ids {
		core, ok := s.products[id]
		if !ok {
			continue
		}
		items = append(items, productListItem{
			ID:           core.ID,
			Name:         core.Name,
			SKU:          core.SKU,
			ImageCount:   core.ImageCount,
			VideoCount:   core.VideoCount,
			ThumbnailURL: core.ThumbnailURL,
			CreatedAt:    core.CreatedAt,
		})
	}

	return items, total
}

func (s *productStore) get(id int64) (productDetail, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	core, ok := s.products[id]
	if !ok {
		return productDetail{}, false
	}
	media, ok := s.media[id]
	if !ok {
		return productDetail{}, false
	}

	return buildDetail(core, media), true
}

func (s *productStore) appendMedia(id int64, imageURLs, videoURLs []string) (productDetail, error) {
	if len(imageURLs) == 0 && len(videoURLs) == 0 {
		return productDetail{}, errors.New("at least one of image_urls or video_urls is required")
	}
	if err := validateURLs("image_urls", imageURLs); err != nil {
		return productDetail{}, err
	}
	if err := validateURLs("video_urls", videoURLs); err != nil {
		return productDetail{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	core, ok := s.products[id]
	if !ok {
		return productDetail{}, errProductNotFound
	}
	media, ok := s.media[id]
	if !ok {
		return productDetail{}, errProductNotFound
	}

	media.ImageURLs = append(media.ImageURLs, imageURLs...)
	media.VideoURLs = append(media.VideoURLs, videoURLs...)
	core.ImageCount = len(media.ImageURLs)
	core.VideoCount = len(media.VideoURLs)
	if core.ThumbnailURL == "" && len(media.ImageURLs) > 0 {
		core.ThumbnailURL = media.ImageURLs[0]
	}

	return buildDetail(core, media), nil
}

func buildDetail(core *productCore, media *productMedia) productDetail {
	return productDetail{
		ID:         core.ID,
		Name:       core.Name,
		SKU:        core.SKU,
		ImageURLs:  append([]string(nil), media.ImageURLs...),
		VideoURLs:  append([]string(nil), media.VideoURLs...),
		CreatedAt:  core.CreatedAt,
		ImageCount: core.ImageCount,
		VideoCount: core.VideoCount,
	}
}

func validateURLs(field string, urls []string) error {
	if len(urls) > maxURLsPerArray {
		return errors.New(field + " exceeds maximum of 20 URLs per request")
	}

	for _, raw := range urls {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return errors.New(field + " contains an empty URL")
		}
		if len(raw) > maxURLLength {
			return errors.New(field + " contains URL longer than 2048 characters")
		}

		u, err := url.Parse(raw)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return errors.New(field + " contains an invalid URL")
		}

		scheme := strings.ToLower(u.Scheme)
		if scheme != "http" && scheme != "https" {
			return errors.New(field + " must contain only http:// or https:// URLs")
		}
	}

	return nil
}
