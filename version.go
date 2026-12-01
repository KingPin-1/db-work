// Package dbwork holds the release version from the VERSION file, so every build and test reads one number.
package dbwork

import (
	_ "embed"
	"strings"
)

//go:embed VERSION
var version string

// Version is the release version from the VERSION file.
func Version() string { return strings.TrimSpace(version) }
