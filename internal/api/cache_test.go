package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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

// ke is the key of the hour from 09:00 to 10:00 in 60 columns.
func ke(t *testing.T, keys func(*http.Request) (string, string)) string {
	k, _ := keys(httptest.NewRequest("GET", "/api/heatmap?from=2026-12-16T09:00:00Z&to=2026-12-16T10:00:00Z&buckets=60", nil))
	return k
}

func TestRoundTimes(t *testing.T) {
	keys := roundTimes(5 * time.Second)
	req := func(q string) *http.Request { return httptest.NewRequest("GET", "/api/heatmap?"+q, nil) }
	a := req("from=2026-12-16T09:00:01.123Z&to=2026-12-16T10:00:01.123Z&top=25")
	b := req("top=25&to=2026-12-16T10:00:04.999Z&from=2026-12-16T09:00:04.999Z")
	c := req("from=2026-12-16T09:01:05Z&to=2026-12-16T10:01:05Z&top=25")
	d := req("from=2026-12-16T09:30:05Z&to=2026-12-16T10:00:05Z&top=25")
	ka, fa := keys(a)
	kb, _ := keys(b)
	kc, fc := keys(c)
	_, fd := keys(d)
	if ka != kb {
		t.Errorf("same 5 seconds, different keys: %q, %q", ka, kb)
	}
	if ka == kc || fa != fc {
		t.Errorf("next minute: key %q (want new), family %q (want %q)", kc, fc, fa)
	}
	if fd == fa {
		t.Errorf("a half-hour window shares the hour's family %q", fd)
	}
	if got := a.URL.Query().Get("to"); got != "2026-12-16T10:00:00Z" {
		t.Errorf("request now asks for to=%q, want the rounded time", got)
	}
	// Two clock readings a few milliseconds apart still share a key.
	g := req("from=2026-12-16T09:00:42.130Z&to=2026-12-16T10:00:42.123Z&buckets=60")
	if kg, _ := keys(g); kg != ke(t, keys) {
		t.Errorf("window a few ms short of an hour: key %q", kg)
	}
	// An hour in 60 columns rounds to whole minutes.
	e := req("from=2026-12-16T09:00:42Z&to=2026-12-16T10:00:42Z&buckets=60")
	f := req("from=2026-12-16T09:00:05Z&to=2026-12-16T10:00:05Z&buckets=60")
	ke, _ := keys(e)
	kf, _ := keys(f)
	if ke != kf || e.URL.Query().Get("to") != "2026-12-16T10:00:00Z" {
		t.Errorf("same minute of an hour in 60 columns: keys %q, %q", ke, kf)
	}
}

// TestFamilyAnswer: the hour window moves on a minute; the first viewer of
// the new window gets the previous window's answer at once.
func TestFamilyAnswer(t *testing.T) {
	var calls atomic.Int32
	slow := func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(100 * time.Millisecond)
		writeJSON(w, http.StatusOK, map[string]string{"to": r.URL.Query().Get("to")})
	}
	c := newShortCache(time.Second, 8)
	c.keys = roundTimes(5 * time.Second)
	srv := httptest.NewServer(c.wrap(slow))
	defer srv.Close()
	get := func(from, to string) (string, time.Duration) {
		start := time.Now()
		resp, err := http.Get(srv.URL + "/?from=" + from + "&to=" + to)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b), time.Since(start)
	}
	if _, d := get("2026-12-16T09:00:00Z", "2026-12-16T10:00:00Z"); d < 100*time.Millisecond {
		t.Errorf("first answer took %v, want a computation", d)
	}
	body, d := get("2026-12-16T09:01:05Z", "2026-12-16T10:01:05Z")
	if d > 50*time.Millisecond || !strings.Contains(body, "10:00:00") {
		t.Errorf("next window: %q after %v, want the previous answer at once", body, d)
	}
	time.Sleep(150 * time.Millisecond)
	if body, _ := get("2026-12-16T09:01:05Z", "2026-12-16T10:01:05Z"); !strings.Contains(body, "10:01:00") || calls.Load() != 2 {
		t.Errorf("after the refresh: %q, calls %d; want the new window, computed once", body, calls.Load())
	}
}
