// Command db-work is a read-only MongoDB and PostgreSQL investigation CLI for AI agents.
package main

import (
	"os"

	"github.com/KingPin-1/db-work/internal/client"
	"github.com/KingPin-1/db-work/internal/engine"
)

// version is set by the release build: -ldflags "-X main.version=3.0.0".
var version string

func main() {
	if version != "" {
		engine.Version = version
	}
	os.Exit(client.Main(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
