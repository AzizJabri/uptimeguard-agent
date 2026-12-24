// Package version knows which release this is.
package version

import (
	"slices"
	"strconv"
	"strings"
)

// Version is set by the release build:
// -ldflags "-X github.com/AzizJabri/uptimeguard-agent/internal/version.Version=1.2.3"
var Version = "dev"

// UserAgent is how the agent introduces itself to the platform and to the
// websites it checks.
func UserAgent() string { return "UptimeGuard-Agent/" + Version }

// Outdated tells whether latest is a newer release than this one. The platform
// may not know this release yet.
func Outdated(latest string) bool {
	newest, own := numbers(latest), numbers(Version)
	return newest != nil && slices.Compare(own, newest) < 0
}

// numbers returns the parts of a release such as 1.2.3, nil for anything else.
func numbers(release string) []int {
	var parts []int
	for part := range strings.SplitSeq(release, ".") {
		number, err := strconv.Atoi(part)
		if err != nil {
			return nil
		}
		parts = append(parts, number)
	}
	return parts
}
