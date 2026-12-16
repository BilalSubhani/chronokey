package api

import (
	"bytes"
	"context"
	"net/http"
	"sync"
	"time"
)

// shortCache serves the same answer to requests with the same query for a
// few seconds, and runs the handler once when many identical requests
// arrive together. It is for endpoints whose answer is a summary that
// changes slowly but is costly to compute (the heatmap scans every change
// in its window): with many viewers, each computation is shared.
//
// An answer up to stale old is still served while one request computes
// its replacement in the background, so viewers don't wait on a refresh.
type shortCache struct {
	ttl   time.Duration
	stale time.Duration
	max   int // entries kept; the oldest are dropped first
	// key, if set, gives the cache key for a request and may rewrite its
	// query so that requests sharing a key get the same answer.
	key func(*http.Request) string

	mu      sync.Mutex
	entries map[string]*cacheEntry
}

type cacheEntry struct {
	ready      chan struct{} // closed once the response below is filled in
	at         time.Time
	refreshing bool // a replacement is being computed (guarded by mu)
	code       int
	ctype      string
	body       []byte
}

func newShortCache(ttl time.Duration, max int) *shortCache {
	return &shortCache{ttl: ttl, stale: 3 * ttl, max: max, entries: map[string]*cacheEntry{}}
}

func (c *shortCache) wrap(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := r.URL.RawQuery
		if c.key != nil {
			key = c.key(r)
		}
		now := time.Now()
		c.mu.Lock()
		e := c.entries[key]
		if e != nil && now.Sub(e.at) > c.ttl {
			select {
			case <-e.ready: // expired
				switch {
				case e.refreshing: // serve it while the new one is computed
				case now.Sub(e.at) <= c.stale && e.code == http.StatusOK:
					e.refreshing = true
					go c.refresh(key, e, h, r.Clone(context.WithoutCancel(r.Context())))
				default: // too old: compute again and wait
					e = nil
				}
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

// refresh computes a replacement for old in the background.
func (c *shortCache) refresh(key string, old *cacheEntry, h http.HandlerFunc, r *http.Request) {
	e := &cacheEntry{ready: make(chan struct{}), at: time.Now()}
	c.fill(key, e, h, r)
	c.mu.Lock()
	defer c.mu.Unlock()
	if e.code == http.StatusOK && c.entries[key] == old {
		c.entries[key] = e
	}
	old.refreshing = false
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

// roundTimes returns a cache key function that rounds the from and to
// query parameters down to a multiple of d, and makes the request use the
// rounded times. Clients asking for "the last hour" send a slightly
// different now each time; rounded, their requests share one answer.
func roundTimes(d time.Duration) func(*http.Request) string {
	return func(r *http.Request) string {
		q := r.URL.Query()
		for _, name := range []string{"from", "to"} {
			if t, err := time.Parse(time.RFC3339Nano, q.Get(name)); err == nil {
				q.Set(name, t.UTC().Truncate(d).Format(time.RFC3339Nano))
			}
		}
		r.URL.RawQuery = q.Encode()
		return r.URL.RawQuery
	}
}
