// Command demo writes a fake shop's traffic to a Valkey primary, so a
// Chronokey demo has history worth looking at: sessions, carts, stock,
// orders, best sellers, rate limiters and the odd price change.
//
//	go run ./demo -addr 127.0.0.1:6379 -rate 100
//
// The password, if any, comes from DEMO_VALKEY_PASSWORD.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/BilalSubhani/chronokey/internal/repl"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:6379", "Valkey or Redis primary (host:port)")
	user := flag.String("user", "", "ACL user (empty for the default user)")
	db := flag.Int("db", 0, "database number")
	rate := flag.Float64("rate", 100, "shopper actions per second (each is 1-12 writes; about 3 on average)")
	shoppers := flag.Int("shoppers", 500, "number of distinct shoppers")
	seed := flag.Uint64("seed", 0, "random seed (0: random)")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if *seed == 0 {
		*seed = rand.Uint64()
	}
	cfg := config{
		addr: *addr, user: *user, password: os.Getenv("DEMO_VALKEY_PASSWORD"), db: *db,
		rate: *rate, shoppers: *shoppers, seed: *seed,
	}
	if err := run(ctx, cfg, log); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "demo:", err)
		os.Exit(1)
	}
}

type config struct {
	addr, user, password string
	db                   int
	rate                 float64
	shoppers             int
	seed                 uint64
}

const tick = 10 * time.Millisecond

// run writes traffic until ctx ends, reconnecting if the connection drops.
func run(ctx context.Context, cfg config, log *slog.Logger) error {
	if cfg.rate <= 0 || cfg.shoppers <= 0 {
		return errors.New("-rate and -shoppers must be above 0")
	}
	s := newShop(cfg.seed, cfg.shoppers, time.Now)
	for {
		err := connect(ctx, cfg, s, log)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		log.Warn("connection lost; retrying in 2s", "err", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// connect writes over one connection. Every tick it sends the actions due
// so far as one pipeline, so the rate holds without a goroutine per user.
func connect(ctx context.Context, cfg config, s *shop, log *slog.Logger) error {
	c, err := repl.DialClient(ctx, cfg.addr, cfg.user, cfg.password)
	if err != nil {
		return err
	}
	defer c.Close()
	if cfg.db != 0 {
		if _, err := c.Do("SELECT", strconv.Itoa(cfg.db)); err != nil {
			return err
		}
	}
	if !s.ready {
		if err := send(c, s.setup()); err != nil {
			return err
		}
		s.ready = true
		log.Info("catalogue ready", "products", len(catalogue), "rate", cfg.rate)
	}

	t := time.NewTicker(tick)
	defer t.Stop()
	start, last := time.Now(), time.Now()
	var done, writes, lastWrites int
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case now := <-t.C:
			due := int(now.Sub(start).Seconds()*cfg.rate) - done
			var cmds [][]string
			for range due {
				cmds = append(cmds, s.next()...)
			}
			done += due
			if len(cmds) == 0 {
				continue
			}
			if err := send(c, cmds); err != nil {
				return err
			}
			writes += len(cmds)
			if now.Sub(last) >= time.Minute {
				log.Info("traffic", "writes_per_sec", float64(writes-lastWrites)/now.Sub(last).Seconds())
				last, lastWrites = now, writes
			}
		}
	}
}

// send pipelines cmds and fails on the first error reply, so a broken
// command shows up instead of being silently skipped.
func send(c *repl.Client, cmds [][]string) error {
	replies, err := c.Pipeline(cmds)
	if err != nil {
		return err
	}
	for i, r := range replies {
		if r.Kind == repl.Error {
			return fmt.Errorf("%v: %s", cmds[i], r.Str)
		}
	}
	return nil
}
