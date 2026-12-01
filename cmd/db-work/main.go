// Command db-work is a read-only MongoDB, PostgreSQL, Redis and Valkey investigation CLI for AI agents.
package main

import (
	"os"

	"github.com/KingPin-1/db-work/internal/client"
	"github.com/KingPin-1/db-work/internal/engine"
)

// version overrides the VERSION file when a build sets it: -ldflags "-X main.version=X.Y.Z".
var version string

func main() {
	if version != "" {
		engine.Version = version
	}
	os.Exit(client.Main(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
