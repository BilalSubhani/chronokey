package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/BilalSubhani/chronokey/internal/reconstruct"
	"github.com/BilalSubhani/chronokey/internal/store"
)

func newTestServer(t *testing.T) (*httptest.Server, *store.Store) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	// No scratch is reachable here; these tests never rebuild a value.
	rb := reconstruct.New(st, "127.0.0.1:1", "", "")
	srv := httptest.NewServer(New(st, rb, "secret-token", slog.New(slog.DiscardHandler)).Handler())
	t.Cleanup(srv.Close)
	return srv, st
}

func get(t *testing.T, url, token string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body map[string]any
	json.NewDecoder(resp.Body).Decode(&body)
	return resp.StatusCode, body
}

func TestAuth(t *testing.T) {
	srv, _ := newTestServer(t)
	for _, tok := range []string{"", "wrong", "secret-tokenX"} {
		if code, _ := get(t, srv.URL+"/api/keys/k/history", tok); code != http.StatusUnauthorized {
			t.Errorf("token %q: status %d, want 401", tok, code)
		}
	}
	if code, _ := get(t, srv.URL+"/api/keys/k/history", "secret-token"); code != http.StatusOK {
		t.Errorf("right token: status %d, want 200", code)
	}
}

func TestHistory(t *testing.T) {
	srv, st := newTestServer(t)
	b := st.NewBatch()
	t0 := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	for i := int64(1); i <= 3; i++ {
		b.AddOp(store.Op{Offset: i, Time: t0, Cmd: "SET", Keys: []string{"user:1/a b"}, UnitEnd: i, Replayable: true})
	}
	if err := b.Commit(false); err != nil {
		t.Fatal(err)
	}
	// Keys with "/" and spaces travel URL-encoded in the path.
	code, body := get(t, srv.URL+"/api/keys/user:1%2Fa%20b/history?limit=2", "secret-token")
	if code != http.StatusOK {
		t.Fatalf("status %d: %v", code, body)
	}
	changes := body["changes"].([]any)
	if body["key"] != "user:1/a b" || len(changes) != 2 {
		t.Errorf("got key %v, %d changes", body["key"], len(changes))
	}
}

func TestBadRequests(t *testing.T) {
	srv, _ := newTestServer(t)
	for _, path := range []string{
		"/api/keys/k/history?db=-1",
		"/api/keys/k/history?limit=0",
		"/api/keys/k/history?from=x",
		"/api/keys/k/at",
		"/api/keys/k/at?t=yesterday",
		"/api/keys/k/at?pos=abc",
		"/api/keys?db=x",
		"/api/keys?limit=0",
		"/api/changes?before=x",
		"/api/changes?since=today",
		"/api/heatmap?buckets=0",
		"/api/heatmap?from=2026-12-13T12:00:00Z&to=2026-12-13T11:00:00Z",
		"/api/stream?after=x",
	} {
		code, body := get(t, srv.URL+path, "secret-token")
		if msg, _ := body["error"].(string); code != http.StatusBadRequest || msg == "" {
			t.Errorf("%s: status %d, want 400", path, code)
		}
	}
	// No history for the key: 404, not a server error.
	if code, _ := get(t, srv.URL+"/api/keys/k/at?t=2026-12-13T12:00:00Z", "secret-token"); code != http.StatusNotFound {
		t.Errorf("unknown history: status %d, want 404", code)
	}
}
