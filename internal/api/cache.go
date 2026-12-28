package api

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// shortCache serves the same answer to requests with the same query for a
// few seconds, and runs the handler once when many identical requests
// arrive together. It is for endpoints whose answer is a summary that
// changes slowly but is costly to compute (the heatmap scans every change
// in its window): with many viewers, each computation is shared.
//
// Nobody waits on a computation while a recent answer to a similar
// question exists: requests in the same family (for the heatmap, the same
// question about a window that has since moved on a few seconds) get the
// family's latest answer, up to stale old, while the new one is computed
// in the background.
type shortCache struct {
	ttl   time.Duration
	stale time.Duration
	max   int // entries kept; the oldest are dropped first
	// keys, if set, gives a request's cache key and family, and may
	// rewrite its query so that requests sharing a key get the same
	// answer. Without it, the key is the query and is its own family.
	keys func(*http.Request) (key, family string)

	mu      sync.Mutex
	entries map[string]*cacheEntry
	latest  map[string]*cacheEntry // newest good answer per family
}

type cacheEntry struct {
	ready chan struct{} // closed once the response below is filled in
	at    time.Time
	code  int
	ctype string
	body  []byte
}

func (e *cacheEntry) done() bool {
	select {
	case <-e.ready:
		return true
	default:
		return false
	}
}

func newShortCache(ttl time.Duration, max int) *shortCache {
	return &shortCache{
		ttl: ttl, stale: 3 * ttl, max: max,
		entries: map[string]*cacheEntry{}, latest: map[string]*cacheEntry{},
	}
}

func (c *shortCache) wrap(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key, family := r.URL.RawQuery, r.URL.RawQuery
		if c.keys != nil {
			key, family = c.keys(r)
		}
		now := time.Now()
		c.mu.Lock()
		e := c.entries[key]
		if e != nil && e.done() && now.Sub(e.at) > c.ttl {
			e = nil // expired: compute again
		}
		owner := e == nil
		if owner {
			e = &cacheEntry{ready: make(chan struct{}), at: now}
			c.evict()
			c.entries[key] = e
		}
		// While e is being computed, serve the family's latest answer if it
		// is recent enough.
		var serve *cacheEntry
		if !e.done() {
			if l := c.latest[family]; l != nil && now.Sub(l.at) <= c.stale {
				serve = l
			}
		}
		c.mu.Unlock()

		switch {
		case serve != nil && owner:
			go c.fill(key, family, e, h, r.Clone(context.WithoutCancel(r.Context())))
		case serve != nil:
		case owner:
			c.fill(key, family, e, h, r)
			serve = e
		default:
			select {
			case <-e.ready:
			case <-r.Context().Done():
				return
			}
			serve = e
		}
		w.Header().Set("Content-Type", serve.ctype)
		w.WriteHeader(serve.code)
		w.Write(serve.body)
	}
}

// fill runs the handler for e. Waiters are released even if it panics;
// errors are passed to them but not kept. A good answer becomes its
// family's latest.
func (c *shortCache) fill(key, family string, e *cacheEntry, h http.HandlerFunc, r *http.Request) {
	e.code = http.StatusInternalServerError
	defer func() {
		c.mu.Lock()
		if e.code != http.StatusOK {
			if c.entries[key] == e {
				delete(c.entries, key)
			}
		} else if l := c.latest[family]; l == nil || l.at.Before(e.at) {
			c.latest[family] = e
		}
		c.mu.Unlock()
		close(e.ready)
	}()
	rec := &recorder{header: http.Header{}, code: http.StatusOK}
	h(rec, r)
	e.code, e.ctype, e.body = rec.code, rec.header.Get("Content-Type"), rec.buf.Bytes()
}

// evict drops expired entries and families' answers too old to serve,
// then the oldest entry if still full. Called with c.mu held.
func (c *shortCache) evict() {
	now := time.Now()
	var oldest string
	for k, e := range c.entries {
		if now.Sub(e.at) > c.ttl && e.done() {
			delete(c.entries, k)
			continue
		}
		if oldest == "" || e.at.Before(c.entries[oldest].at) {
			oldest = k
		}
	}
	if len(c.entries) >= c.max && oldest != "" {
		delete(c.entries, oldest)
	}
	for f, e := range c.latest {
		if now.Sub(e.at) > c.stale {
			delete(c.latest, f)
		}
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
// query parameters down to a multiple of d, or of the heatmap's column
// width if that is longer, and makes the request use the rounded times.
// Clients asking for "the last hour" send a slightly different now each
// time; rounded, their requests share one answer. Rounding to a column
// moves the picture by whole columns, so nothing visible is lost, and a
// costly window is computed once per column, not once per d. The family
// is the query without the times but with the window's length, so "the
// last hour" a minute ago can stand in for "the last hour" now.
func roundTimes(d time.Duration) func(*http.Request) (key, family string) {
	return func(r *http.Request) (string, string) {
		q := r.URL.Query()
		var times [2]time.Time
		for i, name := range []string{"from", "to"} {
			if t, err := time.Parse(time.RFC3339Nano, q.Get(name)); err == nil {
				times[i] = t.UTC()
			}
		}
		if !times[0].IsZero() && !times[1].IsZero() {
			// Round the window to whole columns and keep its length exact,
			// so clocks read a few milliseconds apart still agree.
			step := d
			if buckets, err := intParam(q.Get("buckets"), 60); err == nil && buckets > 0 {
				step = max(d, (times[1].Sub(times[0]) / time.Duration(buckets)).Round(d))
			}
			window := times[1].Sub(times[0]).Round(step)
			times[1] = times[1].Truncate(step)
			times[0] = times[1].Add(-window)
		} else {
			for i := range times {
				times[i] = times[i].Truncate(d)
			}
		}
		for i, name := range []string{"from", "to"} {
			if !times[i].IsZero() {
				q.Set(name, times[i].Format(time.RFC3339Nano))
			}
		}
		r.URL.RawQuery = q.Encode()
		f := url.Values{}
		for k, v := range q {
			if k != "from" && k != "to" {
				f[k] = v
			}
		}
		if !times[0].IsZero() && !times[1].IsZero() {
			f.Set("window", times[1].Sub(times[0]).String())
		} else if !times[0].IsZero() || !times[1].IsZero() {
			return r.URL.RawQuery, r.URL.RawQuery // one fixed end: its own family
		}
		return r.URL.RawQuery, f.Encode()
	}
}
