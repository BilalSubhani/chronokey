package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestShortCache(t *testing.T) {
	var calls atomic.Int32
	slow := func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(50 * time.Millisecond)
		if r.URL.Query().Get("fail") != "" {
			writeError(w, http.StatusBadRequest, "no")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"q": r.URL.RawQuery})
	}
	c := newShortCache(200*time.Millisecond, 4)
	srv := httptest.NewServer(c.wrap(slow))
	defer srv.Close()
	fetch := func(q string) (int, string) {
		resp, err := http.Get(srv.URL + "/?" + q)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	// 20 identical requests at once: computed once, all get the answer.
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if code, body := fetch("a=1"); code != 200 || body == "" {
				t.Errorf("got %d %q", code, body)
			}
		})
	}
	wg.Wait()
	if n := calls.Load(); n != 1 {
		t.Errorf("handler ran %d times for 20 identical requests, want 1", n)
	}
	fetch("a=2") // another query is computed separately
	if n := calls.Load(); n != 2 {
		t.Errorf("calls %d, want 2", n)
	}
	// Expired but recent: the old answer comes back at once, and one
	// replacement is computed in the background.
	time.Sleep(250 * time.Millisecond)
	start := time.Now()
	for range 5 {
		fetch("a=1")
	}
	if d := time.Since(start); d > 40*time.Millisecond {
		t.Errorf("expired answer took %v to serve, want it without waiting", d)
	}
	time.Sleep(100 * time.Millisecond)
	if n := calls.Load(); n != 3 {
		t.Errorf("calls after expiry %d, want 3 (one refresh)", n)
	}
	// Much older than the TTL: computed again while the caller waits.
	time.Sleep(700 * time.Millisecond)
	start = time.Now()
	fetch("a=1")
	if d := time.Since(start); d < 50*time.Millisecond || calls.Load() != 4 {
		t.Errorf("stale answer: took %v, calls %d; want a fresh computation", d, calls.Load())
	}
	// Errors reach the caller but aren't kept.
	if code, _ := fetch("fail=1"); code != http.StatusBadRequest {
		t.Errorf("error status %d", code)
	}
	fetch("fail=1")
	if n := calls.Load(); n != 6 {
		t.Errorf("calls after two failures %d, want 6", n)
	}
	// The cache stays bounded.
	for i := range 10 {
		fetch("b=" + string(rune('a'+i)))
	}
	c.mu.Lock()
	n := len(c.entries)
	c.mu.Unlock()
	if n > 4 {
		t.Errorf("%d entries, want at most 4", n)
	}
}

func TestRoundTimes(t *testing.T) {
	key := roundTimes(5 * time.Second)
	a := httptest.NewRequest("GET", "/api/heatmap?from=2026-12-16T09:00:01.123Z&to=2026-12-16T10:00:01.123Z&top=25", nil)
	b := httptest.NewRequest("GET", "/api/heatmap?top=25&to=2026-12-16T10:00:04.999Z&from=2026-12-16T09:00:04.999Z", nil)
	c := httptest.NewRequest("GET", "/api/heatmap?from=2026-12-16T09:00:05Z&to=2026-12-16T10:00:05Z&top=25", nil)
	ka, kb, kc := key(a), key(b), key(c)
	if ka != kb {
		t.Errorf("same 5 seconds, different keys: %q, %q", ka, kb)
	}
	if ka == kc {
		t.Errorf("next 5 seconds shares the key %q", ka)
	}
	if got := a.URL.Query().Get("to"); got != "2026-12-16T10:00:00Z" {
		t.Errorf("request now asks for to=%q, want the rounded time", got)
	}
}
