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
	time.Sleep(250 * time.Millisecond) // expired: computed again
	fetch("a=1")
	if n := calls.Load(); n != 3 {
		t.Errorf("calls after expiry %d, want 3", n)
	}
	// Errors reach the caller but aren't kept.
	if code, _ := fetch("fail=1"); code != http.StatusBadRequest {
		t.Errorf("error status %d", code)
	}
	fetch("fail=1")
	if n := calls.Load(); n != 5 {
		t.Errorf("calls after two failures %d, want 5", n)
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
