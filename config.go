package main

import (
	"bufio"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const (
	envFile         = "/etc/uptimeguard-agent/agent.env"
	defaultStateDir = "/var/lib/uptimeguard-agent"
)

// Config holds the local settings. The platform can't change any of them.
type Config struct {
	stateDir string
	rules    Rules
	// Certificate authorities trusted by checks, nil for those of the system
	roots *x509.CertPool
	// Where the file system of the machine is; empty if it can't be seen,
	// which is the case in a container without the mount
	hostRoot string
}

func loadConfig() (*Config, error) {
	if err := loadEnvFile(envFile); err != nil {
		return nil, err
	}
	config := &Config{stateDir: os.Getenv("UPTIMEGUARD_STATE_DIR"), hostRoot: "/"}
	if config.stateDir == "" {
		config.stateDir = defaultStateDir
	}
	// Set in the Docker image
	if root := os.Getenv("UPTIMEGUARD_HOST_ROOT"); root != "" {
		config.hostRoot = root
		if _, err := os.Stat(filepath.Join(root, "etc")); err != nil {
			config.hostRoot = ""
		}
	}
	var err error
	if config.rules, err = parseRules(os.Getenv("UPTIMEGUARD_ALLOW"), os.Getenv("UPTIMEGUARD_DENY")); err != nil {
		return nil, err
	}
	if path := os.Getenv("UPTIMEGUARD_CA_FILE"); path != "" {
		if config.roots, err = loadRoots(path); err != nil {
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

// Credentials connect this machine to one agent on the platform.
type Credentials struct {
	URL string `json:"url"`
	Key string `json:"key"`
	// Tells whether a setup token was already used, without storing it
	TokenHash string `json:"token_hash,omitempty"`
}

var errNotConnected = errors.New(
	"this machine is not connected yet. Create an agent on the Agents page and run the command shown there")

func (c *Config) credentialsPath() string { return filepath.Join(c.stateDir, "agent.json") }

func (c *Config) loadCredentials() (Credentials, error) {
	var credentials Credentials
	data, err := os.ReadFile(c.credentialsPath())
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return credentials, errNotConnected
	case errors.Is(err, fs.ErrPermission):
		return credentials, errors.New("only root can read the key of the agent, please use sudo")
	case err != nil:
		return credentials, err
	}
	if err := json.Unmarshal(data, &credentials); err != nil || credentials.Key == "" {
		return credentials, fmt.Errorf("%s is damaged, please connect this machine again", c.credentialsPath())
	}
	return credentials, nil
}

func (c *Config) saveCredentials(credentials Credentials) error {
	if err := c.checkStateDir(); err != nil {
		return err
	}
	data, err := json.Marshal(credentials)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(c.stateDir, ".agent-*") // readable by its owner only
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	if err = errors.Join(err, file.Sync(), file.Close()); err != nil {
		return err
	}
	// Written by root during setup, read by the user of the service
	if info, err := os.Stat(c.stateDir); err == nil && os.Geteuid() == 0 {
		if owner, ok := info.Sys().(*syscall.Stat_t); ok {
			if err := os.Chown(file.Name(), int(owner.Uid), int(owner.Gid)); err != nil {
				return err
			}
		}
	}
	return os.Rename(file.Name(), c.credentialsPath())
}

// checkStateDir makes sure that a key can be stored. A setup token works only
// once, so this has to be known before it is used.
func (c *Config) checkStateDir() error {
	if err := os.MkdirAll(c.stateDir, 0o700); err != nil {
		return err
	}
	probe, err := os.CreateTemp(c.stateDir, ".probe-*")
	if err != nil {
		return fmt.Errorf("the key can't be stored: %w", err)
	}
	probe.Close()
	return os.Remove(probe.Name())
}

// checkServerURL refuses to send a key over an unencrypted connection.
func checkServerURL(address string) (string, error) {
	parsed, err := url.Parse(strings.TrimRight(address, "/"))
	if err != nil || parsed.Host == "" {
		return "", fmt.Errorf("%q is not a valid server address", address)
	}
	if parsed.Scheme != "https" && !(parsed.Scheme == "http" && os.Getenv("UPTIMEGUARD_ALLOW_HTTP") == "1") {
		return "", errors.New("the server address must start with https://")
	}
	return parsed.String(), nil
}
