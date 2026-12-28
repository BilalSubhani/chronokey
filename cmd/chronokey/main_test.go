package main

import (
	"flag"
	"strings"
	"testing"
	"time"
)

func TestParseSize(t *testing.T) {
	for in, want := range map[string]int64{
		"0": 0, "1048576": 1 << 20, "512KiB": 512 << 10, "1MiB": 1 << 20, "2GiB": 2 << 30,
		"1MB": 1_000_000, "10KB": 10_000, "100B": 100,
	} {
		if got, err := parseSize(in); err != nil || got != want {
			t.Errorf("%s: %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "MiB", "-1", "1XB", "1.5MiB", "99999999999GiB"} {
		if _, err := parseSize(in); err == nil {
			t.Errorf("%q: no error", in)
		}
	}
}

func TestRetainFlag(t *testing.T) {
	r := &retention{keep: 7 * 24 * time.Hour}
	for _, v := range []string{"session:*=30d", "cache:*=forever", "12h"} {
		if err := r.Set(v); err != nil {
			t.Fatal(err)
		}
	}
	c := r.config()
	if c.Keep != 12*time.Hour || len(c.Rules) != 2 || c.Rules[0].Keep != 30*24*time.Hour || c.Rules[1].Keep != 0 {
		t.Errorf("%+v", c)
	}
	forever := &retention{}
	if forever.Set("forever"); forever.config() != nil {
		t.Error("forever with no rules should turn retention off")
	}
	for _, bad := range []string{"", "7", "x=", "=7d", "-1h", "0d", "soon"} {
		if err := (&retention{}).Set(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func TestFlagsFromEnv(t *testing.T) {
	newFS := func() (*flag.FlagSet, *string, *size, *patterns, *retention) {
		fs := flag.NewFlagSet("t", flag.ContinueOnError)
		listen := fs.String("listen", "127.0.0.1:7379", "")
		maxValue := sizeFlag(fs, "max-value", 1<<20, "")
		var skip patterns
		fs.Var(&skip, "skip", "")
		retain := &retention{keep: 7 * 24 * time.Hour}
		fs.Var(retain, "retain", "")
		return fs, listen, maxValue, &skip, retain
	}
	t.Setenv("CHRONOKEY_LISTEN", "0.0.0.0:7379")
	t.Setenv("CHRONOKEY_MAX_VALUE", "2MiB")
	t.Setenv("CHRONOKEY_SKIP", "cache:* tmp:*")
	t.Setenv("CHRONOKEY_RETAIN", "30d session:*=90d")

	fs, listen, maxValue, skip, retain := newFS()
	if err := parseFlags(fs, []string{"-listen", "127.0.0.1:9000"}); err != nil {
		t.Fatal(err)
	}
	if *listen != "127.0.0.1:9000" {
		t.Errorf("flag should win over env: %s", *listen)
	}
	if *maxValue != 2<<20 {
		t.Errorf("max-value %d", *maxValue)
	}
	if len(*skip) != 2 || (*skip)[1] != "tmp:*" {
		t.Errorf("skip %q", *skip)
	}
	if c := retain.config(); c.Keep != 30*24*time.Hour || len(c.Rules) != 1 || c.Rules[0].Pattern != "session:*" {
		t.Errorf("retain %+v", c)
	}

	t.Setenv("CHRONOKEY_MAX_VALUE", "lots")
	fs, _, _, _, _ = newFS()
	if err := parseFlags(fs, nil); err == nil || !strings.Contains(err.Error(), "CHRONOKEY_MAX_VALUE") {
		t.Errorf("bad env value: %v", err)
	}
}
