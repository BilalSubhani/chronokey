// Command chronokey records every write to a Redis or Valkey primary
// and lets you see what any key held at any moment.
package main

import (
	"flag"
	"fmt"
	"os"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println("chronokey", version)
		return
	}

	fmt.Fprintln(os.Stderr, "chronokey: nothing to run yet (week 1 work in progress)")
	os.Exit(1)
}
