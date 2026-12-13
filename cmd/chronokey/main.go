// Command chronokey records every write to a Redis or Valkey primary
// and lets you see what any key held at any moment.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/pprof"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/BilalSubhani/chronokey/internal/api"
	"github.com/BilalSubhani/chronokey/internal/capture"
	"github.com/BilalSubhani/chronokey/internal/parse"
	"github.com/BilalSubhani/chronokey/internal/reconstruct"
	"github.com/BilalSubhani/chronokey/internal/repl"
	"github.com/BilalSubhani/chronokey/internal/store"
	"github.com/BilalSubhani/chronokey/web"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const usage = `Usage:
  chronokey serve [flags]           record a primary and serve the history API
  chronokey history [flags] <key>   list a key's changes (asks a running serve)
  chronokey get [flags] <key>       a key's value at a moment (asks a running serve)
  chronokey tail [flags]            follow a primary and print changes as JSON
  chronokey version                 print the version

Run "chronokey <command> -h" for the flags of a command.

Secrets are read from the environment, never from flags, so they don't
show up in the process list or shell history:
  CHRONOKEY_REPL_PASSWORD     the primary's replication user
  CHRONOKEY_SHADOW_PASSWORD   the shadow's default user, if it has one
  CHRONOKEY_SCRATCH_PASSWORD  the scratch's default user, if it has one
  CHRONOKEY_API_TOKEN         API token; if unset, serve creates one in
                              <data>/api-token and the CLI reads it there
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "serve":
		err = runServe(os.Args[2:])
	case "history":
		err = runHistory(os.Args[2:])
	case "get":
		err = runGet(os.Args[2:])
	case "tail":
		err = runTail(os.Args[2:])
	case "version", "-version", "--version":
		fmt.Println("chronokey", version)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "chronokey:", err)
		os.Exit(1)
	}
}

func replicaFlags(fs *flag.FlagSet) (primary, user *string) {
	primary = fs.String("primary", "127.0.0.1:6379", "primary address (host:port)")
	user = fs.String("user", "chronokey", "ACL user for replication (empty for the default user)")
	return
}

func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	primary, user := replicaFlags(fs)
	shadow := fs.String("shadow", "127.0.0.1:6380", "shadow Valkey address (dedicated: its data is replaced)")
	shadowListen := fs.String("shadow-listen", "127.0.0.1:0", "where Chronokey accepts the shadow's replication connection")
	scratch := fs.String("scratch", "127.0.0.1:6381", "scratch Valkey 8.1+ with import-mode yes (dedicated: flushed on every rebuild)")
	data := fs.String("data", "chronokey-data", "data directory")
	listen := fs.String("listen", "127.0.0.1:7379", "API address; keep it on localhost unless it is behind a proxy with TLS")
	every := fs.Int("checkpoint-every", capture.DefaultCheckpointEvery, "checkpoint a key after this many changes")
	cpuProfile := fs.String("cpuprofile", "", "write a CPU profile to this file (for performance work)")
	fs.Parse(args)

	if *cpuProfile != "" {
		f, err := os.Create(*cpuProfile)
		if err != nil {
			return err
		}
		defer f.Close()
		if err := pprof.StartCPUProfile(f); err != nil {
			return err
		}
		defer pprof.StopCPUProfile()
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	if err := os.MkdirAll(*data, 0o700); err != nil {
		return err
	}
	token, err := serverToken(*data)
	if err != nil {
		return err
	}
	st, err := store.Open(filepath.Join(*data, "history"))
	if err != nil {
		return err
	}
	defer st.Close()
	rb := reconstruct.New(st, *scratch, "", os.Getenv("CHRONOKEY_SCRATCH_PASSWORD"))
	defer rb.Close()

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           routes(api.New(st, rb, token, log).Handler()),
		ReadHeaderTimeout: 10 * time.Second,
		// Ends live streams when serve stops.
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	go srv.Serve(ln)
	log.Info("API listening", "addr", ln.Addr().String())

	err = capture.Run(ctx, capture.Config{
		Replica: repl.ReplicaConfig{
			Addr: *primary, User: *user, Password: os.Getenv("CHRONOKEY_REPL_PASSWORD"),
		},
		Shadow:          shadowConfig(*shadow, *shadowListen),
		Store:           st,
		CheckpointEvery: *every,
		Logger:          log,
	})
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv.Shutdown(sctx)
	return err
}

// routes sends /api/ to the API and everything else to the web UI.
func routes(apiHandler http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/api/", apiHandler)
	mux.Handle("/", web.Handler())
	return mux
}

// serverToken returns the API token: CHRONOKEY_API_TOKEN, or the one in
// <data>/api-token, created (readable by the owner only) on first start.
func serverToken(data string) (string, error) {
	if t := os.Getenv("CHRONOKEY_API_TOKEN"); t != "" {
		return t, nil
	}
	path := filepath.Join(data, "api-token")
	if b, err := os.ReadFile(path); err == nil {
		return strings.TrimSpace(string(b)), nil
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := hex.EncodeToString(raw)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	_, err = f.WriteString(token + "\n")
	return token, err
}

// apiClient talks to a running "chronokey serve".
type apiClient struct {
	base  string
	token string
}

func clientFlags(fs *flag.FlagSet) (apiAddr, data *string, db *int) {
	apiAddr = fs.String("api", "127.0.0.1:7379", "address of a running chronokey serve")
	data = fs.String("data", "chronokey-data", "data directory of that serve (for the API token)")
	db = fs.Int("db", 0, "database number")
	return
}

func newAPIClient(addr, data string) (*apiClient, error) {
	token := os.Getenv("CHRONOKEY_API_TOKEN")
	if token == "" {
		b, err := os.ReadFile(filepath.Join(data, "api-token"))
		if err != nil {
			return nil, fmt.Errorf("no API token: set CHRONOKEY_API_TOKEN or point -data at the serve's data directory (%w)", err)
		}
		token = strings.TrimSpace(string(b))
	}
	return &apiClient{base: "http://" + addr, token: token}, nil
}

func (c *apiClient) get(path string, q url.Values, out any) error {
	req, err := http.NewRequest("GET", c.base+path+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := (&http.Client{Timeout: 60 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		var e struct{ Error string }
		if json.Unmarshal(body, &e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("API returned %s", resp.Status)
	}
	return json.Unmarshal(body, out)
}

func keyArg(fs *flag.FlagSet) (string, error) {
	if fs.NArg() != 1 {
		return "", errors.New("give exactly one key (flags go before the key)")
	}
	return fs.Arg(0), nil
}

func runHistory(args []string) error {
	fs := flag.NewFlagSet("history", flag.ExitOnError)
	apiAddr, data, db := clientFlags(fs)
	limit := fs.Int("limit", 100, "at most this many changes (max 1000)")
	values := fs.Bool("values", false, "also show the value after each change")
	fs.Parse(args)
	key, err := keyArg(fs)
	if err != nil {
		return err
	}
	c, err := newAPIClient(*apiAddr, *data)
	if err != nil {
		return err
	}
	q := url.Values{"db": {strconv.Itoa(*db)}, "limit": {strconv.Itoa(*limit)}}
	if *values {
		q.Set("values", "1")
	}
	var resp struct{ Changes []api.Entry }
	if err := c.get("/api/keys/"+url.PathEscape(key)+"/history", q, &resp); err != nil {
		return err
	}
	if len(resp.Changes) == 0 {
		fmt.Println("no changes recorded")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprint(w, "TIME\tPOSITION\tCOMMAND")
	if *values {
		fmt.Fprint(w, "\tVALUE AFTER")
	}
	fmt.Fprintln(w)
	for _, e := range resp.Changes {
		fmt.Fprintf(w, "%s\t%d\t%s", e.Time.Local().Format("2006-01-02 15:04:05.000"), e.Position, e.Cmd)
		if *values {
			fmt.Fprintf(w, "\t%s", describe(e.Value, e.ValueError))
		}
		fmt.Fprintln(w)
	}
	return w.Flush()
}

func runGet(args []string) error {
	fs := flag.NewFlagSet("get", flag.ExitOnError)
	apiAddr, data, db := clientFlags(fs)
	at := fs.String("at", "", `moment: RFC 3339 time ("2026-12-13T14:03:22Z") or how long ago ("90s", "5m")`)
	pos := fs.Int64("pos", -1, "store position (from history) instead of a time")
	fs.Parse(args)
	key, err := keyArg(fs)
	if err != nil {
		return err
	}
	q := url.Values{"db": {strconv.Itoa(*db)}}
	switch {
	case *pos >= 0:
		q.Set("pos", strconv.FormatInt(*pos, 10))
	case *at != "":
		t, err := parseMoment(*at)
		if err != nil {
			return err
		}
		q.Set("t", t.UTC().Format(time.RFC3339Nano))
	default:
		q.Set("t", time.Now().UTC().Format(time.RFC3339Nano))
	}
	c, err := newAPIClient(*apiAddr, *data)
	if err != nil {
		return err
	}
	var resp struct{ Value api.ValueJSON }
	if err := c.get("/api/keys/"+url.PathEscape(key)+"/at", q, &resp); err != nil {
		return err
	}
	v := resp.Value
	fmt.Printf("at:       %s (position %d)\n", v.Time.Local().Format("2006-01-02 15:04:05.000"), v.Position)
	if !v.Exists {
		fmt.Println("value:    (key did not exist)")
		return nil
	}
	fmt.Printf("type:     %s\n", v.Type)
	if v.ExpireAt != nil {
		fmt.Printf("expires:  %s\n", time.UnixMilli(*v.ExpireAt).Local().Format("2006-01-02 15:04:05.000"))
	}
	b, _ := json.MarshalIndent(v.Data, "          ", "  ")
	fmt.Printf("value:    %s\n", b)
	return nil
}

// parseMoment accepts an RFC 3339 time or a duration meaning "that long ago".
func parseMoment(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, nil
	}
	d, err := time.ParseDuration(strings.TrimPrefix(s, "-"))
	if err != nil || d < 0 {
		return time.Time{}, fmt.Errorf("bad -at %q: want an RFC 3339 time or a duration like 5m", s)
	}
	return time.Now().Add(-d), nil
}

func describe(v *api.ValueJSON, errMsg string) string {
	switch {
	case errMsg != "":
		return "(" + errMsg + ")"
	case v == nil || !v.Exists:
		return "(absent)"
	}
	b, _ := json.Marshal(v.Data)
	s := string(b)
	if len(s) > 80 {
		s = s[:77] + "..."
	}
	return s
}

func runTail(args []string) error {
	fs := flag.NewFlagSet("tail", flag.ExitOnError)
	primary, user := replicaFlags(fs)
	shadow := fs.String("shadow", "", "shadow Valkey address (host:port); empty runs without a shadow")
	shadowListen := fs.String("shadow-listen", "127.0.0.1:0", "where Chronokey accepts the shadow's replication connection")
	fs.Parse(args)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Status goes to stderr, changes to stdout, so stdout can be piped.
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	out := json.NewEncoder(os.Stdout)

	return capture.Run(ctx, capture.Config{
		Replica: repl.ReplicaConfig{
			Addr: *primary, User: *user, Password: os.Getenv("CHRONOKEY_REPL_PASSWORD"),
		},
		OnChange: func(c parse.Change) error { return out.Encode(c) },
		Shadow:   shadowConfig(*shadow, *shadowListen),
		Logger:   log,
	})
}

func shadowConfig(addr, listen string) *capture.ShadowConfig {
	if addr == "" {
		return nil
	}
	return &capture.ShadowConfig{
		Addr:     addr,
		Password: os.Getenv("CHRONOKEY_SHADOW_PASSWORD"),
		Listen:   listen,
	}
}
