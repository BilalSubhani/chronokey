package api

import (
	"bytes"
	"net/http"
	"sync"
	"time"
)

// shortCache serves the same answer to requests with the same query for a
// few seconds, and runs the handler once when many identical requests
// arrive together. It is for endpoints whose answer is a summary that
// changes slowly but is costly to compute (the heatmap scans every change
// in its window): with many viewers, each computation is shared.
type shortCache struct {
	ttl time.Duration
	max int // entries kept; the oldest are dropped first

	mu      sync.Mutex
	entries map[string]*cacheEntry
}

type cacheEntry struct {
	ready chan struct{} // closed once the response below is filled in
	at    time.Time
	code  int
	ctype string
	body  []byte
}

func newShortCache(ttl time.Duration, max int) *shortCache {
	return &shortCache{ttl: ttl, max: max, entries: map[string]*cacheEntry{}}
}

func (c *shortCache) wrap(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := r.URL.RawQuery
		now := time.Now()
		c.mu.Lock()
		e := c.entries[key]
		if e != nil && now.Sub(e.at) > c.ttl {
			select {
			case <-e.ready: // expired: compute again
				e = nil
			default: // still being computed: wait for it
			}
		}
		owner := e == nil
		if owner {
			e = &cacheEntry{ready: make(chan struct{}), at: now}
			c.evict()
			c.entries[key] = e
		}
		c.mu.Unlock()

		if owner {
			c.fill(key, e, h, r)
		} else {
			select {
			case <-e.ready:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", e.ctype)
		w.WriteHeader(e.code)
		w.Write(e.body)
	}
}

// fill runs the handler for e. Waiters are released even if it panics;
// errors are passed to them but not kept.
func (c *shortCache) fill(key string, e *cacheEntry, h http.HandlerFunc, r *http.Request) {
	e.code = http.StatusInternalServerError
	defer func() {
		if e.code != http.StatusOK {
			c.mu.Lock()
			if c.entries[key] == e {
				delete(c.entries, key)
			}
			c.mu.Unlock()
		}
		close(e.ready)
	}()
	rec := &recorder{header: http.Header{}, code: http.StatusOK}
	h(rec, r)
	e.code, e.ctype, e.body = rec.code, rec.header.Get("Content-Type"), rec.buf.Bytes()
}

// evict drops expired entries, then the oldest if still full. Called with
// c.mu held.
func (c *shortCache) evict() {
	now := time.Now()
	var oldest string
	for k, e := range c.entries {
		if now.Sub(e.at) > c.ttl {
			select {
			case <-e.ready:
				delete(c.entries, k)
				continue
			default:
			}
		}
		if oldest == "" || e.at.Before(c.entries[oldest].at) {
			oldest = k
		}
	}
	if len(c.entries) >= c.max && oldest != "" {
		delete(c.entries, oldest)
	}
}

// recorder captures a handler's response.
type recorder struct {
	header http.Header
	code   int
	buf    bytes.Buffer
}

func (r *recorder) Header() http.Header         { return r.header }
func (r *recorder) WriteHeader(code int)        { r.code = code }
func (r *recorder) Write(b []byte) (int, error) { return r.buf.Write(b) }
