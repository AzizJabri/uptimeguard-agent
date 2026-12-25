// Package config reads the local settings of the agent.
package config

import (
	"bufio"
	"crypto/x509"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/AzizJabri/uptimeguard-agent/internal/rules"
)

const (
	// EnvFile is where the settings of the service are.
	EnvFile         = "/etc/uptimeguard-agent/agent.env"
	defaultStateDir = "/var/lib/uptimeguard-agent"
)

// Every setting that the agent and its installer know
var settings = []string{
	"UPTIMEGUARD_ALLOW", "UPTIMEGUARD_ALLOW_HTTP", "UPTIMEGUARD_CA_FILE", "UPTIMEGUARD_DENY", "UPTIMEGUARD_HOST_ROOT",
	"UPTIMEGUARD_STATE_DIR", "UPTIMEGUARD_TOKEN", "UPTIMEGUARD_URL",
}

// Config holds the local settings. The platform can't change any of them.
type Config struct {
	StateDir string
	Rules    rules.Rules
	// Certificate authorities trusted by checks, nil for those of the system
	Roots *x509.CertPool
	// Where the file system of the machine is; empty if it can't be seen,
	// which is the case in a container without the mount
	HostRoot string
}

// Load reads the settings from EnvFile and the environment.
func Load() (*Config, error) {
	if err := loadEnvFile(EnvFile); err != nil {
		return nil, err
	}
	config := &Config{StateDir: os.Getenv("UPTIMEGUARD_STATE_DIR"), HostRoot: "/"}
	if config.StateDir == "" {
		config.StateDir = defaultStateDir
	}
	// Set in the Docker image
	if root := os.Getenv("UPTIMEGUARD_HOST_ROOT"); root != "" {
		config.HostRoot = root
		if _, err := os.Stat(filepath.Join(root, "etc")); err != nil {
			config.HostRoot = ""
		}
	}
	var err error
	if config.Rules, err = rules.Parse(os.Getenv("UPTIMEGUARD_ALLOW"), os.Getenv("UPTIMEGUARD_DENY")); err != nil {
		return nil, err
	}
	if path := os.Getenv("UPTIMEGUARD_CA_FILE"); path != "" {
		if config.Roots, err = loadRoots(path); err != nil {
			return nil, err
		}
	}
	return config, nil
}

// loadEnvFile reads KEY=value lines. Variables that are already set win.
func loadEnvFile(path string) error {
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	lines := bufio.NewScanner(file)
	for lines.Scan() {
		line := strings.TrimSpace(lines.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, found := strings.Cut(line, "=")
		if !found {
			// A rule that is silently ignored would be a security problem
			return fmt.Errorf("%s: %q is not in the form NAME=value", path, line)
		}
		key, value = strings.TrimSpace(key), strings.Trim(strings.TrimSpace(value), `"'`)
		if strings.ContainsAny(key, " \t") || strings.HasPrefix(key, "UPTIMEGUARD_") && !slices.Contains(settings, key) {
			return fmt.Errorf("%s: there is no setting %q", path, key)
		}
		if _, set := os.LookupEnv(key); !set {
			os.Setenv(key, value)
		}
	}
	return lines.Err()
}

func loadRoots(path string) (*x509.CertPool, error) {
	pem, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("UPTIMEGUARD_CA_FILE: %w", err)
	}
	roots, err := x509.SystemCertPool()
	if err != nil {
		roots = x509.NewCertPool()
	}
	if !roots.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("UPTIMEGUARD_CA_FILE: %s contains no certificate", path)
	}
	return roots, nil
}
