// Package version holds the build identity, set with -ldflags -X by the
// release workflow. A plain "go build" reports "dev".
package version

import "fmt"

var (
	// Version is the release tag, e.g. v0.1.0-alpha.1.
	Version = "dev"
	// BuiltAt is the UTC build time.
	BuiltAt = "unknown"
	// GitHash is the commit the binary was built from.
	GitHash = "unknown"
)

// String is the text printed by the -version flag.
func String() string {
	return fmt.Sprintf("datahelmsman %s (built %s, commit %s)", Version, BuiltAt, GitHash)
}
