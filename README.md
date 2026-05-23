# Source Asia - Backend Assignment

This repository contains a single Go HTTP service implementing both required parts:

1. Part 1: per-user rate-limited request API
2. Part 2: product catalog API with image/video URL media

## Tech choices

- Language: Go (standard library only)
- Runtime storage: in-memory maps/slices
- Server: one process, one port (`:8080`)

## AI usage note

AI tools were used to speed up boilerplate generation, endpoint scaffolding, and README drafting. Logic, validation behavior, and final code decisions were reviewed and finalized in this repository.

## How to run

Prerequisite: Go 1.22+ installed.

```bash
go run .
```

Server starts on:

```text
http://localhost:8080
```

## Part 1 - Rate-limited API

### Behavior summary

- Window type: rolling 1-minute window
- Limit: 5 accepted requests per `user_id` per rolling minute
- On limit exceed: `429 Too Many Requests`
- Invalid input: `400 Bad Request`
- Success status for `POST /request`: `201 Created`
- Rejected count semantics in stats: cumulative since server start

### Endpoint: `POST /request`

Request body:

```json
{
  "user_id": "string (required, non-empty)",
  "payload": "any JSON value (required)"
}
```

Success (`201`):

```json
{
  "message": "request accepted",
  "user_id": "u1",
  "accepted_in_current_window": 1
}
```

Rate limited (`429`):

```json
{
  "error": "rate limit exceeded: max 5 accepted requests per user per rolling 1-minute window",
  "user_id": "u1",
  "accepted_in_current_window": 5,
  "rejected_cumulative": 2
}
```

### Endpoint: `GET /stats`

Response (`200`):

```json
{
  "window_seconds": 60,
  "users": {
    "u1": {
      "accepted_in_current_window": 3,
      "rejected_cumulative": 4
    }
  },
  "totals": {
    "accepted_in_current_window": 3,
    "rejected_cumulative": 4,
    "users": 1
  }
}
```

### Part 1 curl examples

```bash
curl -i -X POST http://localhost:8080/request \
  -H "Content-Type: application/json" \
  -d '{"user_id":"u1","payload":{"action":"ping"}}'
```

```bash
curl -i http://localhost:8080/stats
```

## Part 2 - Product catalog with media

### Validation rules

- `name` required, non-empty (trimmed)
- `sku` required, non-empty (trimmed), unique
- URL arrays are optional on create
- URL rules:
  - must be non-empty strings
  - max length 2048 characters
  - must parse as valid URL
  - scheme must be `http` or `https`
- Max URLs per array per request: 20
- Duplicate `sku` on create: `409 Conflict`

### Data model (in memory)

- `products` map: core product fields used for list responses (`id`, `name`, `sku`, counts, thumbnail, timestamps)
- `media` map: large URL arrays per product (`image_urls`, `video_urls`)
- `skuToID` map: uniqueness index for SKU
- `order` slice: deterministic creation order for pagination

This split ensures list queries avoid loading/serializing full media arrays.

### Endpoint: `POST /products`

Request:

```json
{
  "name": "Widget A",
  "sku": "SKU-001",
  "image_urls": [
    "https://cdn.example.com/products/sku-001/img-1.jpg"
  ],
  "video_urls": [
    "https://cdn.example.com/products/sku-001/demo.mp4"
  ]
}
```

Success: `201 Created` with full product payload including generated `id`.

### Endpoint: `GET /products`

Purpose: fast list/grid response.

- Does **not** return full `image_urls` and `video_urls` arrays per item
- Supports pagination query params:
  - `limit` (default 20, max 100)
  - `offset` (default 0)

Example:

```bash
curl -s "http://localhost:8080/products?limit=20&offset=0"
```

Response shape:

```json
{
  "items": [
    {
      "id": 1,
      "name": "Widget A",
      "sku": "SKU-001",
      "image_count": 1,
      "video_count": 1,
      "thumbnail_url": "https://cdn.example.com/products/sku-001/img-1.jpg",
      "created_at": "2026-05-23T00:00:00Z"
    }
  ],
  "limit": 20,
  "offset": 0,
  "total": 1
}
```

### Endpoint: `GET /products/{id}`

Returns full detail with complete media arrays.

Unknown ID returns `404 Not Found`.

### Endpoint: `POST /products/{id}/media`

Request:

```json
{
  "image_urls": ["https://cdn.example.com/products/sku-001/img-2.jpg"],
  "video_urls": ["https://cdn.example.com/products/sku-001/how-to.mp4"]
}
```

Rules:

- at least one of `image_urls` or `video_urls` required
- appends to existing media
- unknown ID returns `404`
- empty body / no URLs returns `400`

## More curl examples (Part 2)

Create product:

```bash
curl -i -X POST http://localhost:8080/products \
  -H "Content-Type: application/json" \
  -d '{
    "name":"Widget A",
    "sku":"SKU-001",
    "image_urls":["https://cdn.example.com/products/sku-001/img-1.jpg"],
    "video_urls":["https://cdn.example.com/products/sku-001/demo.mp4"]
  }'
```

List products:

```bash
curl -i "http://localhost:8080/products?limit=20&offset=0"
```

Get detail:

```bash
curl -i http://localhost:8080/products/1
```

Append media:

```bash
curl -i -X POST http://localhost:8080/products/1/media \
  -H "Content-Type: application/json" \
  -d '{
    "image_urls":["https://cdn.example.com/products/sku-001/img-2.jpg"]
  }'
```

## Concurrency and correctness notes

- Part 1 rate limiter is protected with a mutex around per-user window updates; concurrent requests for the same `user_id` cannot exceed 5 accepted events in the window.
- Product catalog store is protected with `sync.RWMutex` for safe concurrent reads/writes.

## Production limitations (brief)

- Single-process in-memory state only
- Restart loses all data
- Not horizontally scalable as-is (per-instance memory diverges)
- No auth, no TLS termination, no persistence layer, no observability stack

## What would change in production (PostgreSQL + CDN)

- PostgreSQL schema split:
  - `products` table for core fields
  - `product_media` table for media URLs and types
  - indexes on `sku`, `created_at`, `(product_id, media_type)`
- List endpoint would query only product core columns and aggregate/count fields (or precomputed counters/materialized views)
- Detail endpoint would load media rows for the selected product only
- Media files would be uploaded to object storage/CDN; API stores references/metadata only
- Distributed rate limiting would use Redis or a shared store with atomic counters/sliding window logic
