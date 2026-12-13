package main

import (
	"context"
	"log/slog"
	"os"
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
