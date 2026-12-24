// Package version knows which release this is.
package version

// Version is set by the release build:
// -ldflags "-X github.com/AzizJabri/uptimeguard-agent/internal/version.Version=1.2.3"
var Version = "dev"

// UserAgent is how the agent introduces itself to the platform and to the
// websites it checks.
func UserAgent() string { return "UptimeGuard-Agent/" + Version }
