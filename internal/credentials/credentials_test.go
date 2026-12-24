package credentials

import (
	"context"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AzizJabri/uptimeguard-agent/internal/config"
	"github.com/AzizJabri/uptimeguard-agent/internal/platformtest"
)

func TestMain(m *testing.M) {
	log.SetOutput(io.Discard)
	m.Run()
}

func testConfig(t *testing.T) *config.Config {
	return &config.Config{StateDir: t.TempDir(), HostRoot: "/"}
}

func TestSetup(t *testing.T) {
	platform, cfg, ctx := platformtest.New(t), testConfig(t), context.Background()
	if _, err := Current(ctx, cfg); !errors.Is(err, ErrNotConnected) {
		t.Error(err)
	}

	t.Setenv("UPTIMEGUARD_URL", platform.URL+"/")
	t.Setenv("UPTIMEGUARD_TOKEN", "enr_1")
	first, err := Current(ctx, cfg)
	if err != nil || first.Key != "upm_1" || first.URL != platform.URL {
		t.Fatal(first, err)
	}
	info, _ := os.Stat(path(cfg.StateDir))
	if info.Mode().Perm() != 0o600 {
		t.Error(info.Mode())
	}
	if stored, _ := os.ReadFile(path(cfg.StateDir)); strings.Contains(string(stored), "enr_1") {
		t.Error("the setup token was stored")
	}
	// A container starts again with the same, used token
	if again, err := Current(ctx, cfg); err != nil || again != first {
		t.Error(again, err)
	}
	// An invalid new token doesn't break a working agent
	t.Setenv("UPTIMEGUARD_TOKEN", "enr_wrong")
	if kept, err := Current(ctx, cfg); err != nil || kept != first {
		t.Error(kept, err)
	}
	platform.Key, platform.Token = "upm_2", "enr_2"
	t.Setenv("UPTIMEGUARD_TOKEN", "enr_2")
	if moved, err := Current(ctx, cfg); err != nil || moved.Key != "upm_2" {
		t.Error(moved, err)
	}
	t.Setenv("UPTIMEGUARD_TOKEN", "upm_direct")
	if direct, err := Current(ctx, cfg); err != nil || direct.Key != "upm_direct" {
		t.Error(direct, err)
	}
}

func TestTokenIsNotWasted(t *testing.T) {
	if os.Geteuid() == 0 {
		// root may write everywhere, so use something that is no directory
		file := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		cfg := &config.Config{StateDir: file}
		platform := platformtest.New(t)
		if _, _, err := Connect(context.Background(), cfg, platform.URL, "enr_1"); err == nil || platform.Token == "" {
			t.Error("the token was used although the key can't be stored:", err)
		}
	}
}

func TestServerAddress(t *testing.T) {
	for address, valid := range map[string]bool{
		"https://api.example.com/api/v1/": true, "http://api.example.com": false, "api.example.com": false, "": false, "ftp://x": false,
	} {
		if _, err := checkServerURL(address); (err == nil) != valid {
			t.Errorf("%q: %v", address, err)
		}
	}
}

func TestWait(t *testing.T) {
	platform, cfg := platformtest.New(t), testConfig(t)
	t.Setenv("UPTIMEGUARD_URL", platform.URL)
	t.Setenv("UPTIMEGUARD_TOKEN", "enr_wrong")
	started := time.Now()
	if _, err := Wait(context.Background(), cfg); err == nil || time.Since(started) > time.Second {
		t.Error("a refused token doesn't get better by waiting:", err)
	}
	platform.Answer = 503
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := Wait(ctx, cfg); err == nil || ctx.Err() == nil {
		t.Error("should have tried until the end:", err)
	}
}
