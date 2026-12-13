package api

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/BilalSubhani/chronokey/internal/reconstruct"
	"github.com/BilalSubhani/chronokey/internal/store"
)

func TestPublic(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := New(st, reconstruct.New(st, "127.0.0.1:1", "", ""), "secret-token", slog.New(slog.DiscardHandler))
	s.SetPublic(1)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	if code, body := get(t, srv.URL+"/api/keys", ""); code != http.StatusOK {
		t.Errorf("read without login: %d %v", code, body)
	}
	if code, body := get(t, srv.URL+"/api/session", ""); code != http.StatusOK || body["public"] != true {
		t.Errorf("session: %d %v", code, body)
	}
	// Writes still need the token.
	resp, err := http.Post(srv.URL+"/api/restore/preview", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("POST without login: %d, want 401", resp.StatusCode)
	}

	// One live stream at a time: the second is turned away.
	first, err := http.Get(srv.URL + "/api/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Body.Close()
	if first.StatusCode != http.StatusOK {
		t.Fatalf("first stream: %d", first.StatusCode)
	}
	if code, _ := get(t, srv.URL+"/api/stream", ""); code != http.StatusServiceUnavailable {
		t.Errorf("second stream: %d, want 503", code)
	}
}

func TestNotPublicByDefault(t *testing.T) {
	srv, _ := newTestServer(t)
	if code, _ := get(t, srv.URL+"/api/keys", ""); code != http.StatusUnauthorized {
		t.Errorf("read without login: %d, want 401", code)
	}
}

func TestHealth(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := New(st, reconstruct.New(st, "127.0.0.1:1", "", ""), "secret-token", slog.New(slog.DiscardHandler))
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	if code, _ := get(t, srv.URL+"/api/health", ""); code != http.StatusServiceUnavailable {
		t.Errorf("before sync: %d, want 503", code)
	}
	s.Synced()
	if code, body := get(t, srv.URL+"/api/health", ""); code != http.StatusOK || body["status"] != "ok" {
		t.Errorf("after sync: %d %v", code, body)
	}
}
