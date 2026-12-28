package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/BilalSubhani/chronokey/internal/reconstruct"
	"github.com/BilalSubhani/chronokey/internal/restore"
	"github.com/BilalSubhani/chronokey/internal/store"
)

func post(t *testing.T, url, token, body string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest("POST", url, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestRestoreOffByDefault(t *testing.T) {
	srv, _ := newTestServer(t)
	if _, body := get(t, srv.URL+"/api/restore", "secret-token"); body["enabled"] != false {
		t.Errorf("status: %v", body)
	}
	for _, path := range []string{"/api/restore/preview", "/api/restore"} {
		if code, _ := post(t, srv.URL+path, "secret-token", `{}`); code != http.StatusForbidden {
			t.Errorf("%s with restore off: status %d, want 403", path, code)
		}
	}
	// The API token alone never reaches restore, even with it off.
	if code, _ := post(t, srv.URL+"/api/restore", "wrong", `{}`); code != http.StatusUnauthorized {
		t.Errorf("no API token: status %d, want 401", code)
	}
}

func TestRestoreChecks(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rb := reconstruct.New(st, "127.0.0.1:1", "", "")
	log := slog.New(slog.DiscardHandler)
	s := New(st, rb, "secret-token", log)
	// No primary is reachable: these requests must be refused before
	// anything talks to it.
	s.EnableRestore(restore.New(restore.Config{Addr: "127.0.0.1:1"}, st, rb, log), "restore-token")
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	if _, body := get(t, srv.URL+"/api/restore", "secret-token"); body["enabled"] != true {
		t.Errorf("status: %v", body)
	}
	for _, tt := range []struct {
		path, body string
		want       int
	}{
		{"/api/restore", `{"plan": "x", "restore_token": "secret-token"}`, http.StatusForbidden}, // the API token isn't the restore token
		{"/api/restore", `{"plan": "x", "restore_token": ""}`, http.StatusForbidden},
		{"/api/restore", `{"plan": "x", "restore_token": "restore-token"}`, http.StatusNotFound}, // no such plan
		{"/api/restore", `{"plan": "x", "restore_token": "restore-token", "force": true}`, http.StatusBadRequest},
		{"/api/restore", `not json`, http.StatusBadRequest},
		{"/api/restore/preview", `{"key": "k"}`, http.StatusBadRequest},                     // no moment
		{"/api/restore/preview", `{"key": "k", "t": "yesterday"}`, http.StatusBadRequest},   // bad time
		{"/api/restore/preview", `{"db": -1, "key": "k", "pos": 5}`, http.StatusBadRequest}, // bad db
		{"/api/restore/preview", `{"pos": 5}`, http.StatusUnprocessableEntity},              // no key or pattern
		{"/api/restore/preview", `{"key": "k", "match": "*", "pos": 5}`, http.StatusUnprocessableEntity},
		{"/api/restore/preview", `{"match": "nothing:*", "pos": 5}`, http.StatusUnprocessableEntity}, // no recorded keys
	} {
		if code, body := post(t, srv.URL+tt.path, "secret-token", tt.body); code != tt.want {
			t.Errorf("%s %s: status %d (%v), want %d", tt.path, tt.body, code, body["error"], tt.want)
		}
	}
}

func TestStatus(t *testing.T) {
	srv, _ := newTestServer(t)
	if code, body := get(t, srv.URL+"/api/status", "secret-token"); code != http.StatusOK || body["restore"] != false || body["disk"] != nil {
		t.Errorf("status without a disk monitor: %d %v", code, body)
	}
}
