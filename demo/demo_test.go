package main

import (
	"context"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BilalSubhani/chronokey/internal/repl"
)

func TestShop(t *testing.T) {
	s := newShop(1, 50, time.Now)
	kinds := map[string]int{}
	for range 20000 {
		cmds := s.next()
		if len(cmds) == 0 {
			t.Fatal("an action wrote nothing")
		}
		if cmds[0][0] == "MULTI" && cmds[len(cmds)-1][0] != "EXEC" {
			t.Fatalf("MULTI without EXEC: %v", cmds)
		}
		for _, c := range cmds {
			kinds[c[0]]++
		}
	}
	for _, want := range []string{"HSET", "HINCRBY", "HDEL", "MULTI", "DECRBY", "ZINCRBY", "LPUSH", "SADD", "SREM", "INCR", "PFADD", "INCRBYFLOAT"} {
		if kinds[want] == 0 {
			t.Errorf("no %s in 20000 actions", want)
		}
	}
	// The tracked carts match what was written: no negative quantities.
	for u, cart := range s.carts {
		for sku, q := range cart {
			if q <= 0 {
				t.Errorf("cart %d has %d of %s", u, q, sku)
			}
		}
	}
}

// TestRun writes to a real Valkey for a moment and checks every command
// was accepted (send fails on any error reply).
func TestRun(t *testing.T) {
	addr := os.Getenv("CHRONOKEY_TEST_SCRATCH")
	if addr == "" {
		t.Skip("set CHRONOKEY_TEST_SCRATCH to a Valkey whose data may be replaced")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	cfg := config{addr: addr, db: 3, rate: 2000, shoppers: 20, seed: 7}
	errs := make(chan error, 1)
	go func() {
		errs <- connect(ctx, cfg, newShop(cfg.seed, cfg.shoppers, time.Now), slog.New(slog.DiscardHandler))
	}()
	if err := <-errs; err != context.DeadlineExceeded {
		t.Fatalf("connect: %v", err)
	}
	c, err := repl.DialClient(context.Background(), addr, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Do("SELECT", "3")
	defer c.Do("FLUSHDB")
	n, err := c.Do("DBSIZE")
	if err != nil || n.Int < 50 {
		t.Errorf("DBSIZE %d, %v: expected the catalogue and more", n.Int, err)
	}
	orders, _ := c.Do("LLEN", "orders:recent")
	if orders.Int == 0 {
		t.Error("no orders after about 3000 actions")
	}
}

// TestShopBounded checks the shop's data can't grow without end on a demo
// that runs for weeks: every key it writes is either one of a fixed set
// (the catalogue, stock, wishlists and so on) or given an expiry.
func TestShopBounded(t *testing.T) {
	s := newShop(1, 50, time.Now)
	expires := map[string]bool{}
	written := map[string]bool{}
	for range 50000 {
		for _, c := range s.next() {
			if len(c) < 2 || c[0] == "MULTI" || c[0] == "EXEC" {
				continue
			}
			switch c[0] {
			case "EXPIRE", "PEXPIRE", "PEXPIREAT":
				expires[c[1]] = true
			case "DEL":
			default:
				written[c[1]] = true
			}
		}
	}
	// Families of keys without an expiry whose count is fixed: one per
	// product, per user (wishlists) or a single key.
	fixed := []string{"stock:", "product:", "views:", "wishlist:", "bestsellers", "orders:recent", "config:"}
	for k := range written {
		if expires[k] || slices.ContainsFunc(fixed, func(p string) bool { return strings.HasPrefix(k, p) }) {
			continue
		}
		t.Errorf("%s is written but never expires", k)
	}
}
