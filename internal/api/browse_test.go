package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/BilalSubhani/chronokey/internal/store"
)

var base = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

// seed records ops at positions 10, 20, ... one second apart. Each item is
// "db key [key...]".
func seed(t *testing.T, st *store.Store, start int64, items ...string) {
	t.Helper()
	b := st.NewBatch()
	for i, it := range items {
		f := strings.Fields(it)
		db := int(f[0][0] - '0')
		pos := start + int64(i)*10
		b.AddOp(store.Op{Offset: pos, UnitEnd: pos, Time: base.Add(time.Duration(pos/10) * time.Second),
			DB: db, Cmd: "SET", Keys: f[1:], Replayable: true})
	}
	if err := b.Commit(false); err != nil {
		t.Fatal(err)
	}
}

func TestKeysEndpoint(t *testing.T) {
	srv, st := newTestServer(t)
	seed(t, st, 10, "0 session:1", "0 session:2", "0 cart:1", "1 session:3")
	code, body := get(t, srv.URL+"/api/keys?match=session:*", "secret-token")
	keys := body["keys"].([]any)
	if code != 200 || len(keys) != 2 || body["more"] != false {
		t.Fatalf("%d %v", code, body)
	}
	k := keys[0].(map[string]any)
	if k["key"] != "session:1" || k["last_cmd"] != "SET" || k["last_position"] != 10.0 {
		t.Errorf("first key = %v", k)
	}
	// Paging.
	_, body = get(t, srv.URL+"/api/keys?limit=1", "secret-token")
	if body["more"] != true || body["next"] != "cart:1" {
		t.Fatalf("page 1 = %v", body)
	}
	_, body = get(t, srv.URL+"/api/keys?limit=5&after=cart:1", "secret-token")
	if n := len(body["keys"].([]any)); n != 2 || body["more"] != false {
		t.Errorf("page 2 = %v", body)
	}
	_, body = get(t, srv.URL+"/api/keys?db=1", "secret-token")
	if n := len(body["keys"].([]any)); n != 1 {
		t.Errorf("db 1 = %v", body)
	}
}

func TestChangesEndpoint(t *testing.T) {
	srv, st := newTestServer(t)
	seed(t, st, 10, "0 a", "0 b", "0 a b", "1 a", "0 c")
	positions := func(body map[string]any) (out []float64) {
		for _, c := range body["changes"].([]any) {
			out = append(out, c.(map[string]any)["position"].(float64))
		}
		return
	}
	_, body := get(t, srv.URL+"/api/changes", "secret-token")
	if got := fmt.Sprint(positions(body)); got != "[50 40 30 20 10]" || body["next"] != nil {
		t.Errorf("all = %s next=%v", got, body["next"])
	}
	_, body = get(t, srv.URL+"/api/changes?limit=2", "secret-token")
	if got := fmt.Sprint(positions(body)); got != "[50 40]" || body["next"] != 40.0 {
		t.Errorf("page 1 = %s next=%v", got, body["next"])
	}
	_, body = get(t, srv.URL+"/api/changes?limit=2&before=40", "secret-token")
	if got := fmt.Sprint(positions(body)); got != "[30 20]" {
		t.Errorf("page 2 = %s", got)
	}
	// A filter keeps only matching keys of multi-key changes.
	_, body = get(t, srv.URL+"/api/changes?match=a&db=0", "secret-token")
	if got := fmt.Sprint(positions(body)); got != "[30 10]" {
		t.Errorf("a in db 0 = %s", got)
	}
	c := body["changes"].([]any)[0].(map[string]any)
	if fmt.Sprint(c["keys"]) != "[a]" {
		t.Errorf("filtered keys = %v", c["keys"])
	}
	_, body = get(t, srv.URL+"/api/changes?since="+url.QueryEscape(base.Add(3*time.Second).Format(time.RFC3339)), "secret-token")
	if got := fmt.Sprint(positions(body)); got != "[50 40 30]" {
		t.Errorf("since = %s", got)
	}
}

func TestHeatmapEndpoint(t *testing.T) {
	srv, st := newTestServer(t)
	// Positions 10..100 at base+1s..base+10s: "hot" 6 times, "cold" 4.
	// Buckets are [0s, 5s) and [5s, 10s]: hot at 1 2 4 | 5 7 9.
	seed(t, st, 10, "0 hot", "0 hot", "0 cold", "0 hot", "0 hot", "0 cold", "0 hot", "0 cold", "0 hot", "0 cold")
	q := url.Values{"from": {base.Format(time.RFC3339)}, "to": {base.Add(10 * time.Second).Format(time.RFC3339)}, "buckets": {"2"}}
	code, body := get(t, srv.URL+"/api/heatmap?"+q.Encode(), "secret-token")
	if code != 200 {
		t.Fatalf("%d %v", code, body)
	}
	keys := body["keys"].([]any)
	hot := keys[0].(map[string]any)
	if hot["key"] != "hot" || hot["total"] != 6.0 || fmt.Sprint(hot["counts"]) != "[3 3]" {
		t.Errorf("hot = %v", hot)
	}
	if fmt.Sprint(body["all"]) != "[4 6]" || body["bucket_ms"] != 5000.0 || body["truncated"] != false {
		t.Errorf("all = %v bucket_ms = %v", body["all"], body["bucket_ms"])
	}
	q.Set("top", "1")
	q.Set("match", "c*")
	_, body = get(t, srv.URL+"/api/heatmap?"+q.Encode(), "secret-token")
	if keys := body["keys"].([]any); len(keys) != 1 || keys[0].(map[string]any)["key"] != "cold" {
		t.Errorf("c* = %v", body["keys"])
	}
}

func TestStream(t *testing.T) {
	srv, st := newTestServer(t)
	seed(t, st, 10, "0 old")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/stream?match=new:*", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	sc := bufio.NewScanner(resp.Body)
	readEvent := func() (id string, data map[string]any) {
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "id: "):
				id = line[4:]
			case strings.HasPrefix(line, "data: "):
				json.Unmarshal([]byte(line[6:]), &data)
			case line == "" && id != "":
				return
			}
		}
		t.Fatalf("stream ended: %v", sc.Err())
		return
	}
	// Only changes after the stream started, and only matching ones.
	seed(t, st, 20, "0 skip", "0 new:1")
	if id, data := readEvent(); id != "30" || data["keys"].([]any)[0] != "new:1" {
		t.Fatalf("first event id=%s data=%v", id, data)
	}
	seed(t, st, 40, "0 new:2")
	if id, _ := readEvent(); id != "40" {
		t.Fatalf("second event id=%s", id)
	}

	// Reconnecting with Last-Event-ID resumes after it.
	req2, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/stream", nil)
	req2.Header.Set("Authorization", "Bearer secret-token")
	req2.Header.Set("Last-Event-ID", "20")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	sc = bufio.NewScanner(resp2.Body)
	if id, _ := readEvent(); id != "30" {
		t.Fatalf("resumed at id=%s, want 30", id)
	}
}

func TestSession(t *testing.T) {
	srv, st := newTestServer(t)
	seed(t, st, 10, "0 k")
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	do := func(method, path, body string, hdr ...string) int {
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	origin := srv.URL
	if code := do("GET", "/api/keys", ""); code != 401 {
		t.Errorf("before login: %d", code)
	}
	if code := do("POST", "/api/session", `{"token":"nope"}`, "Origin", origin); code != 401 {
		t.Errorf("wrong token: %d", code)
	}
	if code := do("POST", "/api/session", `{"token":"secret-token"}`, "Origin", "https://evil.example"); code != 403 {
		t.Errorf("cross-origin login: %d", code)
	}
	if code := do("POST", "/api/session", `{"token":"secret-token"}`, "Origin", origin); code != 200 {
		t.Fatalf("login: %d", code)
	}
	u, _ := url.Parse(srv.URL + "/api/")
	ck := jar.Cookies(u)
	if len(ck) != 1 || ck[0].Name != sessionCookie || len(ck[0].Value) != 64 || ck[0].Value == "secret-token" {
		t.Fatalf("cookie = %v", ck)
	}
	if code := do("GET", "/api/keys", ""); code != 200 {
		t.Errorf("with cookie: %d", code)
	}
	if code := do("DELETE", "/api/session", "", "Origin", "https://evil.example"); code != 403 {
		t.Errorf("cross-origin logout: %d", code)
	}
	if code := do("DELETE", "/api/session", "", "Origin", origin); code != 200 {
		t.Errorf("logout: %d", code)
	}
	if code := do("GET", "/api/keys", ""); code != 401 {
		t.Errorf("after logout: %d", code)
	}
	// A wrong bearer token is refused even with no cookie fallback.
	if code := do("GET", "/api/keys", "", "Authorization", "Bearer nope"); code != 401 {
		t.Errorf("wrong bearer: %d", code)
	}
}

func TestHistoryWindows(t *testing.T) {
	srv, st := newTestServer(t)
	var items []string
	for range 10 {
		items = append(items, "0 k")
	}
	seed(t, st, 10, items...) // positions 10..100
	pos := func(body map[string]any) string {
		var out []string
		for _, c := range body["changes"].([]any) {
			out = append(out, fmt.Sprint(c.(map[string]any)["position"]))
		}
		return strings.Join(out, " ")
	}
	cases := map[string]string{
		"limit=3":                "10 20 30",
		"limit=3&latest=1":       "80 90 100",
		"limit=3&latest=1&to=50": "30 40 50",
		"limit=4&around=60":      "40 50 60 70",
		"limit=4&around=20":      "10 20 30 40",
		"limit=4&around=100":     "80 90 100",
	}
	for q, want := range cases {
		code, body := get(t, srv.URL+"/api/keys/k/history?"+q, "secret-token")
		if code != 200 || pos(body) != want {
			t.Errorf("%s: %d %q, want %q", q, code, pos(body), want)
		}
	}
}
