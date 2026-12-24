package machine

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/AzizJabri/uptimeguard-agent/internal/version"
)

// Info is what the platform shows about this machine.
type Info struct {
	Version  string  `json:"version"`
	Hostname string  `json:"hostname"`
	OS       string  `json:"os"`
	Arch     string  `json:"arch"`
	Health   *Health `json:"health,omitempty"`
}

// Describe collects everything except the health, which a Sampler measures.
func Describe(root string) Info {
	return Info{Version: version.Version, Hostname: Name(root), OS: system(root), Arch: runtime.GOARCH}
}

// Name is the host name, also from inside a container.
func Name(root string) string {
	if root != "" && root != "/" {
		if name, err := os.ReadFile(filepath.Join(root, "etc/hostname")); err == nil && len(strings.TrimSpace(string(name))) > 0 {
			return strings.TrimSpace(string(name))
		}
	}
	name, _ := os.Hostname()
	return name
}

// system is the name of the operating system, such as "Debian 12".
func system(root string) string {
	if root == "" {
		return "Container"
	}
	data, _ := os.ReadFile(filepath.Join(root, "etc/os-release"))
	for _, line := range strings.Split(string(data), "\n") {
		if name, found := strings.CutPrefix(line, "PRETTY_NAME="); found {
			return strings.Trim(name, `"'`)
		}
	}
	return "Linux"
}
