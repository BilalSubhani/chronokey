// Command chronokey records every write to a Redis or Valkey primary
// and lets you see what any key held at any moment.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/BilalSubhani/chronokey/internal/capture"
	"github.com/BilalSubhani/chronokey/internal/parse"
	"github.com/BilalSubhani/chronokey/internal/repl"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const usage = `Usage:
  chronokey tail [flags]   follow a primary and print every change as JSON
  chronokey version        print the version

The replication password is read from CHRONOKEY_REPL_PASSWORD, not a flag,
so it doesn't show up in the process list or shell history.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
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

func runTail(args []string) error {
	fs := flag.NewFlagSet("tail", flag.ExitOnError)
	primary := fs.String("primary", "127.0.0.1:6379", "primary address (host:port)")
	user := fs.String("user", "chronokey", "ACL user for replication (empty for the default user)")
	fs.Parse(args)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Status goes to stderr, changes to stdout, so stdout can be piped.
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	out := json.NewEncoder(os.Stdout)

	return capture.Run(ctx, capture.Config{
		Replica: repl.ReplicaConfig{
			Addr:     *primary,
			User:     *user,
			Password: os.Getenv("CHRONOKEY_REPL_PASSWORD"),
		},
		OnChange: func(c parse.Change) error { return out.Encode(c) },
		Logger:   log,
	})
}
