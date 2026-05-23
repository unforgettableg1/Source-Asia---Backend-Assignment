package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"
)

func newTestServer() *httptest.Server {
	s := &server{
		rateLimiter: newRateLimiterStore(5, time.Minute),
		products:    newProductStore(),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/request", s.handleRequest)
	mux.HandleFunc("/stats", s.handleStats)
	mux.HandleFunc("/products", s.handleProducts)
	mux.HandleFunc("/products/", s.handleProductByID)

	return httptest.NewServer(mux)
}

func TestRateLimitConcurrentPerUser(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	var wg sync.WaitGroup
	statuses := make(chan int, 30)

	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := http.Post(ts.URL+"/request", "application/json", bytes.NewBufferString(`{"user_id":"u-concurrent","payload":{"ok":true}}`))
			if err != nil {
				statuses <- 0
				return
			}
			defer resp.Body.Close()
			statuses <- resp.StatusCode
		}()
	}

	wg.Wait()
	close(statuses)

	accepted := 0
	rejected := 0
	for code := range statuses {
		switch code {
		case http.StatusCreated:
			accepted++
		case http.StatusTooManyRequests:
			rejected++
		default:
			t.Fatalf("unexpected status code: %d", code)
		}
	}

	if accepted != 5 {
		t.Fatalf("expected exactly 5 accepted requests, got %d", accepted)
	}
	if rejected != 25 {
		t.Fatalf("expected exactly 25 rejected requests, got %d", rejected)
	}
}

func TestProductListVsDetailShape(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	createBody := `{
		"name":"Widget A",
		"sku":"SKU-001",
		"image_urls":["https://cdn.example.com/products/sku-001/img-1.jpg"],
		"video_urls":["https://cdn.example.com/products/sku-001/demo.mp4"]
	}`

	resp, err := http.Post(ts.URL+"/products", "application/json", bytes.NewBufferString(createBody))
	if err != nil {
		t.Fatalf("create request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 from create, got %d", resp.StatusCode)
	}

	var created map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		t.Fatalf("failed to decode create response: %v", err)
	}

	idFloat, ok := created["id"].(float64)
	if !ok {
		t.Fatal("create response missing numeric id")
	}
	id := int64(idFloat)

	listResp, err := http.Get(ts.URL + "/products?limit=20&offset=0")
	if err != nil {
		t.Fatalf("list request failed: %v", err)
	}
	defer listResp.Body.Close()

	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from list, got %d", listResp.StatusCode)
	}

	var listBody map[string]any
	if err := json.NewDecoder(listResp.Body).Decode(&listBody); err != nil {
		t.Fatalf("failed to decode list response: %v", err)
	}

	items, ok := listBody["items"].([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("expected one list item, got: %#v", listBody["items"])
	}

	item, ok := items[0].(map[string]any)
	if !ok {
		t.Fatal("unexpected list item format")
	}

	if _, exists := item["image_urls"]; exists {
		t.Fatal("list item should not include image_urls")
	}
	if _, exists := item["video_urls"]; exists {
		t.Fatal("list item should not include video_urls")
	}

	detailResp, err := http.Get(ts.URL + "/products/" + strconv.FormatInt(id, 10))
	if err != nil {
		t.Fatalf("detail request failed: %v", err)
	}
	defer detailResp.Body.Close()

	if detailResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from detail, got %d", detailResp.StatusCode)
	}

	var detailBody map[string]any
	if err := json.NewDecoder(detailResp.Body).Decode(&detailBody); err != nil {
		t.Fatalf("failed to decode detail response: %v", err)
	}

	if _, exists := detailBody["image_urls"]; !exists {
		t.Fatal("detail response should include image_urls")
	}
	if _, exists := detailBody["video_urls"]; !exists {
		t.Fatal("detail response should include video_urls")
	}
}
