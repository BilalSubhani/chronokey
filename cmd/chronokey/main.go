// Command chronokey records every write to a Redis or Valkey primary
// and lets you see what any key held at any moment.
package main

import (
	"bufio"
	"bytes"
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
	"github.com/BilalSubhani/chronokey/internal/disk"
	"github.com/BilalSubhani/chronokey/internal/parse"
	"github.com/BilalSubhani/chronokey/internal/reconstruct"
	"github.com/BilalSubhani/chronokey/internal/repl"
	"github.com/BilalSubhani/chronokey/internal/restore"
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
  chronokey restore [flags] <key>   put a key (or -match pattern) back to a moment
  chronokey health [-api addr]      exit 0 if a running serve is up and synced
  chronokey token [-data dir]       print the API token serve created
  chronokey version                 print the version

Run "chronokey <command> -h" for the flags of a command.

Every flag can also be set in the environment: -retain is CHRONOKEY_RETAIN,
-max-value is CHRONOKEY_MAX_VALUE, and so on. A flag on the command line
wins. Flags you can repeat (-track, -skip, -retain) take a space-separated
list: CHRONOKEY_RETAIN="7d session:*=30d".

Secrets are read from the environment, never from flags, so they don't
show up in the process list or shell history:
  CHRONOKEY_REPL_PASSWORD     the primary's replication user
  CHRONOKEY_SHADOW_PASSWORD   the shadow's default user, if it has one
  CHRONOKEY_SCRATCH_PASSWORD  the scratch's default user, if it has one
  CHRONOKEY_API_TOKEN         API token; if unset, serve creates one in
                              <data>/api-token and the CLI reads it there
  CHRONOKEY_RESTORE_PASSWORD  the primary's restore user (serve -restore)
  CHRONOKEY_RESTORE_TOKEN     restore token; if unset, serve -restore creates
                              one in <data>/restore-token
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
	case "restore":
		err = runRestore(os.Args[2:])
	case "health":
		err = runHealth(os.Args[2:])
	case "token":
		err = runToken(os.Args[2:])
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
	shadowAdvertise := fs.String("shadow-advertise", "", "address the shadow connects to (default: the -shadow-listen address; set it in containers, e.g. chronokey:7380)")
	scratch := fs.String("scratch", "127.0.0.1:6381", "scratch Valkey 8.1+ with import-mode yes (dedicated: flushed on every rebuild)")
	data := fs.String("data", "chronokey-data", "data directory")
	listen := fs.String("listen", "127.0.0.1:7379", "API address; keep it on localhost unless it is behind a proxy with TLS")
	every := fs.Int("checkpoint-every", capture.DefaultCheckpointEvery, "checkpoint a key after this many changes")
	cpuProfile := fs.String("cpuprofile", "", "write a CPU profile to this file (for performance work)")
	var track, skip patterns
	fs.Var(&track, "track", "record only keys matching this pattern (repeat for more; default: every key)")
	fs.Var(&skip, "skip", "don't record keys matching this pattern (repeat for more; wins over -track)")
	retain := &retention{keep: 7 * 24 * time.Hour}
	fs.Var(retain, "retain", "how long to keep history: 7d (default), 12h, forever; or per pattern, first match wins: 'session:*=30d' (repeat for more)")
	maxValue := sizeFlag(fs, "max-value", 1<<20, "keep at most this much per change or value (512KiB, 1MiB, 0 for no cap); above it only the size and a hash are kept")
	diskWarn := fs.Float64("disk-warn", disk.DefaultLimits.WarnPct, "warn when the disk holding -data is this full (percent; 0 to turn off)")
	diskStop := fs.Float64("disk-stop", disk.DefaultLimits.StopPct, "pause recording when the disk is this full (percent; 0 to turn off)")
	maxStore := sizeFlag(fs, "max-store", 0, "pause recording when the history store reaches this size (50GiB; 0 for no limit)")
	restoreOn := fs.Bool("restore", false, "allow restoring keys on the primary (needs CHRONOKEY_RESTORE_PASSWORD; see docs/decisions/0018-restore.md)")
	restoreUser := fs.String("restore-user", "chronokey-restore", "ACL user for restore writes")
	public := fs.Bool("public", false, "let anyone read the history without logging in (for a public demo; can't be combined with -restore)")
	maxStreams := fs.Int("max-streams", 200, "with -public, at most this many live streams at once (0 for no limit)")
	if err := parseFlags(fs, args); err != nil {
		return err
	}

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
	token, err := secretToken(*data, "CHRONOKEY_API_TOKEN", "api-token")
	if err != nil {
		return err
	}
	if *public && *restoreOn {
		return errors.New("-public and -restore can't be used together: anyone could overwrite keys")
	}
	var restorePassword, restoreToken string
	if *restoreOn {
		if restorePassword = os.Getenv("CHRONOKEY_RESTORE_PASSWORD"); restorePassword == "" {
			return errors.New("-restore needs CHRONOKEY_RESTORE_PASSWORD (the restore user's password on the primary)")
		}
		if restoreToken, err = secretToken(*data, "CHRONOKEY_RESTORE_TOKEN", "restore-token"); err != nil {
			return err
		}
	}
	st, err := store.Open(filepath.Join(*data, "history"))
	if err != nil {
		return err
	}
	defer st.Close()
	rb := reconstruct.New(st, *scratch, "", os.Getenv("CHRONOKEY_SCRATCH_PASSWORD"))
	defer rb.Close()
	// Commands newer than the scratch (a Redis 8 primary's, say) can't be
	// replayed on it: those changes get checkpoints instead.
	canReplay, err := rb.Commands(ctx)
	if err != nil {
		log.Warn("couldn't list the scratch's commands; every command will be replayed", "err", err)
	}

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	monitor := disk.New(*data, disk.Limits{WarnPct: *diskWarn, StopPct: *diskStop, MaxStore: int64(*maxStore)}, st.DiskUsage, log)
	go monitor.Run(ctx, time.Minute)
	apiServer := api.New(st, rb, token, log)
	apiServer.WatchDisk(monitor)
	if *public {
		apiServer.SetPublic(*maxStreams)
		log.Warn("public mode: anyone who can reach the API can read every recorded value")
	}
	if *restoreOn {
		r := restore.New(restore.Config{Addr: *primary, User: *restoreUser, Password: restorePassword}, st, rb, log)
		apiServer.EnableRestore(r, restoreToken)
		log.Warn("restore is on: keys on the primary can be overwritten with the restore token")
	}
	srv := &http.Server{
		Handler:           routes(apiServer.Handler()),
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
		Shadow:          shadowConfig(*shadow, *shadowListen, *shadowAdvertise),
		Store:           st,
		CheckpointEvery: *every,
		Record:          capture.KeyFilter(track, skip),
		MaxValue:        int(*maxValue),
		CanReplay:       canReplay,
		Retention:       retain.config(),
		Paused:          monitor.Paused,
		OnSync:          func(repl.SyncResult) { apiServer.Synced() },
		Logger:          log,
	})
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv.Shutdown(sctx)
	return err
}

// size is a byte count flag that accepts units: 1048576, 512KiB, 1MiB,
// 1MB (decimal units are powers of 1000).
type size int64

func sizeFlag(fs *flag.FlagSet, name string, def int64, usage string) *size {
	s := size(def)
	fs.Var(&s, name, usage)
	return &s
}

func (s *size) String() string { return strconv.FormatInt(int64(*s), 10) }
func (s *size) Set(v string) error {
	n, err := parseSize(v)
	*s = size(n)
	return err
}

func parseSize(v string) (int64, error) {
	units := []struct {
		suffix string
		mult   int64
	}{{"KiB", 1 << 10}, {"MiB", 1 << 20}, {"GiB", 1 << 30}, {"KB", 1e3}, {"MB", 1e6}, {"GB", 1e9}, {"B", 1}}
	orig, mult := v, int64(1)
	for _, u := range units {
		if strings.HasSuffix(v, u.suffix) {
			v, mult = strings.TrimSuffix(v, u.suffix), u.mult
			break
		}
	}
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil || n < 0 || n > (1<<62)/mult {
		return 0, fmt.Errorf("bad size %q: want a number with an optional unit like 512KiB or 1MiB", orig)
	}
	return n * mult, nil
}

// retention is the -retain flag: a default period and per-pattern rules.
type retention struct {
	keep  time.Duration
	rules []capture.RetentionRule
}

func (r *retention) String() string { return "" }
func (r *retention) Set(v string) error {
	pattern, period, isRule := strings.Cut(v, "=")
	if !isRule {
		period = v
	}
	d, err := parsePeriod(period)
	if err != nil {
		return err
	}
	if isRule {
		if pattern == "" {
			return errors.New("empty pattern before =")
		}
		r.rules = append(r.rules, capture.RetentionRule{Pattern: pattern, Keep: d})
	} else {
		r.keep = d
	}
	return nil
}

// config returns nil when everything is kept forever.
func (r *retention) config() *capture.Retention {
	if r.keep == 0 && len(r.rules) == 0 {
		return nil
	}
	return &capture.Retention{Keep: r.keep, Rules: r.rules}
}

// parsePeriod accepts Go durations (12h, 90m), days (7d) and "forever"
// or 0 (no limit).
func parsePeriod(s string) (time.Duration, error) {
	if s == "forever" || s == "0" {
		return 0, nil
	}
	if days, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("bad period %q: want 7d, 12h, 90m or forever", s)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("bad period %q: want 7d, 12h, 90m or forever", s)
	}
	return d, nil
}

// parseFlags parses args, then fills each flag not given there from its
// environment variable: -max-value from CHRONOKEY_MAX_VALUE. Containers
// and service managers are easier to configure that way. Repeatable flags
// take a space-separated list.
func parseFlags(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		return err
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	var err error
	fs.VisitAll(func(f *flag.Flag) {
		if given[f.Name] || err != nil {
			return
		}
		env := envName(f.Name)
		v, ok := os.LookupEnv(env)
		if !ok {
			return
		}
		values := []string{v}
		if _, many := f.Value.(repeatable); many {
			values = strings.Fields(v)
		}
		for _, one := range values {
			if e := f.Value.Set(one); e != nil {
				err = fmt.Errorf("%s: %w", env, e)
				return
			}
		}
	})
	return err
}

// envName is the environment variable for a flag: max-value ->
// CHRONOKEY_MAX_VALUE.
func envName(flagName string) string {
	return "CHRONOKEY_" + strings.ToUpper(strings.ReplaceAll(flagName, "-", "_"))
}

// repeatable marks flags that may be given more than once.
type repeatable interface{ repeatable() }

func (*patterns) repeatable()  {}
func (*retention) repeatable() {}

// patterns is a repeatable flag of key patterns.
type patterns []string

func (p *patterns) String() string { return strings.Join(*p, ",") }
func (p *patterns) Set(v string) error {
	if v == "" {
		return errors.New("empty pattern")
	}
	*p = append(*p, v)
	return nil
}

// routes sends /api/ to the API and everything else to the web UI.
func routes(apiHandler http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/api/", apiHandler)
	mux.Handle("/", web.Handler())
	return mux
}

// secretToken returns a token from the environment variable env, or the
// one in <data>/<file>, created (readable by the owner only) on first use.
func secretToken(data, env, file string) (string, error) {
	if t := os.Getenv(env); t != "" {
		return t, nil
	}
	path := filepath.Join(data, file)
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
	return c.do(req, out)
}

func (c *apiClient) post(path string, in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequest("POST", c.base+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return c.do(req, out)
}

func (c *apiClient) do(req *http.Request, out any) error {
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

// runToken prints the API token from <data>/api-token, for logging in to
// the UI when serve runs in a container (the image has no cat).
func runToken(args []string) error {
	fs := flag.NewFlagSet("token", flag.ExitOnError)
	data := fs.String("data", "chronokey-data", "data directory of the serve")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(*data, "api-token"))
	if err != nil {
		return fmt.Errorf("no generated token (if CHRONOKEY_API_TOKEN is set, that is the token): %w", err)
	}
	fmt.Println(strings.TrimSpace(string(b)))
	return nil
}

// runHealth checks GET /api/health, for container health checks: the
// image has no shell or curl.
func runHealth(args []string) error {
	fs := flag.NewFlagSet("health", flag.ExitOnError)
	apiAddr := fs.String("api", "127.0.0.1:7379", "address of a running chronokey serve")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Get("http://" + *apiAddr + "/api/health")
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("not ready: %s", resp.Status)
	}
	return nil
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
	if err := parseFlags(fs, args); err != nil {
		return err
	}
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
	if err := parseFlags(fs, args); err != nil {
		return err
	}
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
	shadowAdvertise := fs.String("shadow-advertise", "", "address the shadow connects to (default: the -shadow-listen address; set it in containers, e.g. chronokey:7380)")
	if err := parseFlags(fs, args); err != nil {
		return err
	}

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
		Shadow:   shadowConfig(*shadow, *shadowListen, *shadowAdvertise),
		Logger:   log,
	})
}

func shadowConfig(addr, listen, advertise string) *capture.ShadowConfig {
	if addr == "" {
		return nil
	}
	return &capture.ShadowConfig{
		Addr:      addr,
		Password:  os.Getenv("CHRONOKEY_SHADOW_PASSWORD"),
		Listen:    listen,
		Advertise: advertise,
	}
}

func runRestore(args []string) error {
	fs := flag.NewFlagSet("restore", flag.ExitOnError)
	apiAddr, data, db := clientFlags(fs)
	match := fs.String("match", "", "restore every recorded key matching this pattern instead of one key")
	at := fs.String("at", "", `moment: RFC 3339 time or how long ago ("5m")`)
	pos := fs.Int64("pos", -1, "store position (from history) instead of a time")
	yes := fs.Bool("yes", false, "apply without asking (for scripts)")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	req := map[string]any{"db": *db}
	switch {
	case *match != "" && fs.NArg() == 0:
		req["match"] = *match
	case *match == "" && fs.NArg() == 1:
		req["key"] = fs.Arg(0)
	default:
		return errors.New("give one key or -match pattern (flags go before the key)")
	}
	switch {
	case *pos >= 0:
		req["pos"] = *pos
	case *at != "":
		t, err := parseMoment(*at)
		if err != nil {
			return err
		}
		req["t"] = t.UTC().Format(time.RFC3339Nano)
	default:
		return errors.New("give -at or -pos: the moment to go back to")
	}
	c, err := newAPIClient(*apiAddr, *data)
	if err != nil {
		return err
	}
	var plan api.PlanJSON
	if err := c.post("/api/restore/preview", req, &plan); err != nil {
		return err
	}

	fmt.Printf("Back to %s (position %d), db %d:\n\n", plan.Time.Local().Format("2006-01-02 15:04:05.000"), plan.Position, plan.DB)
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ACTION\tKEY\tNOW\tTHEN")
	for _, it := range plan.Items {
		then := describe(it.Target, "")
		if it.Action == restore.Skip {
			then = "(" + it.Reason + ")"
		} else if it.Reason != "" {
			then += " (" + it.Reason + ")"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", it.Action, it.Key, describe(it.Current, ""), then)
	}
	w.Flush()
	n := plan.Counts[restore.Restore] + plan.Counts[restore.Delete]
	fmt.Printf("\n%d to restore, %d to delete, %d unchanged, %d can't be restored.\n",
		plan.Counts[restore.Restore], plan.Counts[restore.Delete], plan.Counts[restore.None], plan.Counts[restore.Skip])
	if n == 0 {
		return nil
	}

	token := os.Getenv("CHRONOKEY_RESTORE_TOKEN")
	if token == "" {
		b, err := os.ReadFile(filepath.Join(*data, "restore-token"))
		if err != nil {
			return fmt.Errorf("no restore token: set CHRONOKEY_RESTORE_TOKEN or point -data at the serve's data directory (%w)", err)
		}
		token = strings.TrimSpace(string(b))
	}
	if !*yes {
		fmt.Printf("Write %d keys on the primary? Type yes: ", n)
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if strings.TrimSpace(line) != "yes" {
			return errors.New("not restored")
		}
	}
	var res struct {
		Restored, Deleted []string
		Failed            map[string]string
	}
	if err := c.post("/api/restore", map[string]string{"plan": plan.ID, "restore_token": token}, &res); err != nil {
		return err
	}
	fmt.Printf("Restored %d, deleted %d.\n", len(res.Restored), len(res.Deleted))
	if len(res.Failed) > 0 {
		for k, e := range res.Failed {
			fmt.Fprintf(os.Stderr, "failed: %s: %s\n", k, e)
		}
		return fmt.Errorf("%d keys failed", len(res.Failed))
	}
	return nil
}
