// Package credentials knows how this machine signs in to the platform.
package credentials

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"strings"

	"github.com/AzizJabri/uptimeguard-agent/internal/api"
	"github.com/AzizJabri/uptimeguard-agent/internal/config"
	"github.com/AzizJabri/uptimeguard-agent/internal/machine"
	"github.com/AzizJabri/uptimeguard-agent/internal/retry"
)

const setupTokenPrefix = "enr_"

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Connect uses up a setup token and stores the key. It returns the name of the agent, too.
func Connect(ctx context.Context, cfg *config.Config, address, token string) (Credentials, string, error) {
	address, err := checkServerURL(address)
	if err != nil {
		return Credentials{}, "", err
	}
	if err := checkStateDir(cfg.StateDir); err != nil {
		return Credentials{}, "", err
	}
	enrolled, err := api.Enroll(ctx, address, token, machine.Describe(cfg.HostRoot))
	if err != nil {
		return Credentials{}, "", err
	}
	credentials := Credentials{URL: address, Key: enrolled.Key, TokenHash: hashToken(token)}
	return credentials, enrolled.Agent.Name, save(cfg.StateDir, credentials)
}

// Current finds out how to sign in. In a container, UPTIMEGUARD_TOKEN is
// either a setup token, used at the first start, or a key.
func Current(ctx context.Context, cfg *config.Config) (Credentials, error) {
	address, token := os.Getenv("UPTIMEGUARD_URL"), os.Getenv("UPTIMEGUARD_TOKEN")
	if token != "" && !strings.HasPrefix(token, setupTokenPrefix) {
		address, err := checkServerURL(address)
		return Credentials{URL: address, Key: token}, err
	}
	stored, err := load(cfg.StateDir)
	if token == "" || (err == nil && stored.TokenHash == hashToken(token)) {
		return stored, err
	}
	connected, name, connectErr := Connect(ctx, cfg, address, token)
	if connectErr == nil {
		log.Printf("Connected as %s", name)
		return connected, nil
	}
	if err == nil {
		log.Printf("The new token was not accepted (%v), using the stored key", connectErr)
		return stored, nil
	}
	return connected, connectErr
}

// Wait is Current for the start of the service: it tries again as long as the
// platform is only away for a moment.
func Wait(ctx context.Context, cfg *config.Config) (Credentials, error) {
	credentials, err := Current(ctx, cfg)
	for wait := retry.First; err != nil && api.IsTemporary(err) && ctx.Err() == nil; wait = retry.Next(wait) {
		log.Printf("%v, trying again", err)
		retry.Sleep(ctx, wait)
		credentials, err = Current(ctx, cfg)
	}
	return credentials, err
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
