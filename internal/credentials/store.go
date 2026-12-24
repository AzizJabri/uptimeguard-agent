package credentials

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// Credentials connect this machine to one agent on the platform.
type Credentials struct {
	URL string `json:"url"`
	Key string `json:"key"`
	// Tells whether a setup token was already used, without storing it
	TokenHash string `json:"token_hash,omitempty"`
}

// ErrNotConnected means that there is no key yet.
var ErrNotConnected = errors.New(
	"this machine is not connected yet. Create an agent on the Agents page and run the command shown there")

func path(stateDir string) string { return filepath.Join(stateDir, "agent.json") }

// load reads the stored key.
func load(stateDir string) (Credentials, error) {
	var credentials Credentials
	data, err := os.ReadFile(path(stateDir))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return credentials, ErrNotConnected
	case errors.Is(err, fs.ErrPermission):
		return credentials, errors.New("only root can read the key of the agent, please use sudo")
	case err != nil:
		return credentials, err
	}
	if err := json.Unmarshal(data, &credentials); err != nil || credentials.Key == "" {
		return credentials, fmt.Errorf("%s is damaged, please connect this machine again", path(stateDir))
	}
	return credentials, nil
}

// save stores the key, readable only by the user of the service.
func save(stateDir string, credentials Credentials) error {
	if err := checkStateDir(stateDir); err != nil {
		return err
	}
	data, err := json.Marshal(credentials)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(stateDir, ".agent-*") // readable by its owner only
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	if err = errors.Join(err, file.Sync(), file.Close()); err != nil {
		return err
	}
	// Written by root during setup, read by the user of the service
	if info, err := os.Stat(stateDir); err == nil && os.Geteuid() == 0 {
		if owner, ok := info.Sys().(*syscall.Stat_t); ok {
			if err := os.Chown(file.Name(), int(owner.Uid), int(owner.Gid)); err != nil {
				return err
			}
		}
	}
	return os.Rename(file.Name(), path(stateDir))
}

// checkStateDir makes sure that a key can be stored. A setup token works only
// once, so this has to be known before it is used.
func checkStateDir(stateDir string) error {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return err
	}
	probe, err := os.CreateTemp(stateDir, ".probe-*")
	if err != nil {
		return fmt.Errorf("the key can't be stored: %w", err)
	}
	probe.Close()
	return os.Remove(probe.Name())
}
