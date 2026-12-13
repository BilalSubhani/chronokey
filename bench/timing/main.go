// Command timing measures how fast Chronokey answers, against a running
// serve, and prints a Markdown report:
//
//   - visibility: how long after a write on the primary it shows up in
//     the key's history (needs -primary);
//   - rebuilds: value-at-a-moment latency, grouped by how many changes
//     were replayed on top of the checkpoint;
//   - reads: keys, history, changes and heatmap latency.
//
// Run it next to some write traffic (go run ./demo):
//
//	go run ./bench/timing -api http://127.0.0.1:7379 -primary 127.0.0.1:6379
//
// The API token comes from CHRONOKEY_API_TOKEN (not needed for -public),
// the primary's password, if any, from BENCH_PRIMARY_PASSWORD.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/BilalSubhani/chronokey/internal/repl"
)

func main() {
	api := flag.String("api", "http://127.0.0.1:7379", "Chronokey base URL")
	primary := flag.String("primary", "", "primary address for the visibility test (empty: skip it)")
	probes := flag.Int("probes", 50, "writes for the visibility test")
	rebuilds := flag.Int("rebuilds", 300, "value-at-a-moment requests")
	reads := flag.Int("reads", 100, "requests per read endpoint")
	flag.Parse()

	c := &client{base: *api, token: os.Getenv("CHRONOKEY_API_TOKEN"), http: &http.Client{Timeout: 30 * time.Second}}
	fmt.Printf("# Chronokey timing, %s\n\n", time.Now().UTC().Format(time.RFC3339))
	if *primary != "" {
		if err := visibility(c, *primary, *probes); err != nil {
			fail(err)
		}
	}
	if err := rebuildTimes(c, *rebuilds); err != nil {
		fail(err)
	}
	if err := readTimes(c, *reads); err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "timing:", err)
	os.Exit(1)
}

type client struct {
	base, token string
	http        *http.Client
}

func (c *client) get(path string, out any) (time.Duration, error) {
	req, err := http.NewRequest("GET", c.base+path, nil)
	if err != nil {
		return 0, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	start := time.Now()
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("GET %s: %s", path, resp.Status)
	}
	err = json.NewDecoder(resp.Body).Decode(out)
	return time.Since(start), err
}

type history struct {
	Changes []struct {
		Position int64 `json:"position"`
		UnitEnd  int64 `json:"unit_end"`
	} `json:"changes"`
}

// visibility writes unique keys on the primary and polls each key's history
// until the write appears.
func visibility(c *client, addr string, n int) error {
	pc, err := repl.DialClient(context.Background(), addr, "", os.Getenv("BENCH_PRIMARY_PASSWORD"))
	if err != nil {
		return fmt.Errorf("primary: %w", err)
	}
	defer pc.Close()
	run := strconv.FormatInt(time.Now().UnixNano(), 36)
	var lat []time.Duration
	for i := range n {
		key := fmt.Sprintf("bench:visible:%s:%d", run, i)
		start := time.Now()
		if _, err := pc.Do("SET", key, "1", "EX", "600"); err != nil {
			return err
		}
		for {
			var h history
			if _, err := c.get("/api/keys/"+url.PathEscape(key)+"/history?limit=1", &h); err != nil {
				return err
			}
			if len(h.Changes) > 0 {
				lat = append(lat, time.Since(start))
				break
			}
			if time.Since(start) > 30*time.Second {
				return fmt.Errorf("%s not visible after 30 s", key)
			}
			time.Sleep(2 * time.Millisecond)
		}
		time.Sleep(20 * time.Millisecond)
	}
	fmt.Println("## Write to visible in history")
	fmt.Println()
	fmt.Printf("%d writes, polled every 2 ms (includes one API round trip).\n\n", n)
	table([]row{summarize("SET on primary → in history", lat)})
	return nil
}

type valueAt struct {
	Value struct {
		Replayed int `json:"replayed"`
	} `json:"value"`
}

// rebuildTimes asks for values at random recorded moments of busy keys.
func rebuildTimes(c *client, n int) error {
	keys, err := busyKeys(c)
	if err != nil {
		return err
	}
	buckets := map[string][]time.Duration{}
	order := []string{"0 (checkpoint only)", "1-9", "10-49", "50-99", "100+"}
	bucket := func(r int) string {
		switch {
		case r == 0:
			return order[0]
		case r < 10:
			return order[1]
		case r < 50:
			return order[2]
		case r < 100:
			return order[3]
		}
		return order[4]
	}
	var all []time.Duration
	for i := range n {
		key := keys[i%len(keys)]
		var h history
		if _, err := c.get("/api/keys/"+url.PathEscape(key)+"/history?limit=1000", &h); err != nil {
			return err
		}
		if len(h.Changes) == 0 {
			continue
		}
		ch := h.Changes[rand.IntN(len(h.Changes))]
		var v valueAt
		d, err := c.get(fmt.Sprintf("/api/keys/%s/at?pos=%d", url.PathEscape(key), ch.UnitEnd), &v)
		if err != nil {
			return err
		}
		b := bucket(v.Value.Replayed)
		buckets[b] = append(buckets[b], d)
		all = append(all, d)
	}
	fmt.Println("## Value at a moment")
	fmt.Println()
	fmt.Printf("%d requests at random recorded moments of %d busy keys, one at a time.\n", len(all), len(keys))
	fmt.Println("Grouped by changes replayed on top of the nearest checkpoint.")
	fmt.Println()
	var rows []row
	for _, b := range order {
		if len(buckets[b]) > 0 {
			rows = append(rows, summarize(b+" replayed", buckets[b]))
		}
	}
	rows = append(rows, summarize("all", all))
	table(rows)
	return nil
}

// busyKeys returns the keys with the most changes in the latest heatmap.
func busyKeys(c *client) ([]string, error) {
	var hm struct {
		Keys []struct {
			Key string `json:"key"`
		} `json:"keys"`
	}
	if _, err := c.get("/api/heatmap?top=20", &hm); err != nil {
		return nil, err
	}
	var keys []string
	for _, k := range hm.Keys {
		keys = append(keys, k.Key)
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("no busy keys: is anything writing to the primary?")
	}
	return keys, nil
}

func readTimes(c *client, n int) error {
	keys, err := busyKeys(c)
	if err != nil {
		return err
	}
	endpoints := []struct{ name, path string }{
		{"keys (100)", "/api/keys?limit=100"},
		{"history (100 changes)", "/api/keys/" + url.PathEscape(keys[0]) + "/history?limit=100"},
		{"changes (100)", "/api/changes?limit=100"},
		{"heatmap (last hour)", "/api/heatmap"},
	}
	var rows []row
	for _, e := range endpoints {
		var lat []time.Duration
		for range n {
			var out any
			d, err := c.get(e.path, &out)
			if err != nil {
				return err
			}
			lat = append(lat, d)
		}
		rows = append(rows, summarize(e.name, lat))
	}
	fmt.Println("## Reads")
	fmt.Println()
	fmt.Printf("%d requests each, one at a time.\n\n", n)
	table(rows)
	return nil
}

type row struct {
	name          string
	n             int
	p50, p95, p99 time.Duration
	max           time.Duration
}

func summarize(name string, d []time.Duration) row {
	s := slices.Clone(d)
	slices.Sort(s)
	at := func(p float64) time.Duration { return s[min(len(s)-1, int(p*float64(len(s))))] }
	return row{name, len(s), at(0.50), at(0.95), at(0.99), s[len(s)-1]}
}

func table(rows []row) {
	fmt.Println("| What | n | p50 | p95 | p99 | max |")
	fmt.Println("|---|---:|---:|---:|---:|---:|")
	for _, r := range rows {
		fmt.Printf("| %s | %d | %s | %s | %s | %s |\n", r.name, r.n, ms(r.p50), ms(r.p95), ms(r.p99), ms(r.max))
	}
	fmt.Println()
}

func ms(d time.Duration) string { return fmt.Sprintf("%.1f ms", float64(d.Microseconds())/1000) }
