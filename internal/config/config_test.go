package config

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agent.env")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestEnvFile(t *testing.T) {
	t.Setenv("UG_TEST_SET", "kept")
	t.Setenv("UG_TEST_NEW", "")
	os.Unsetenv("UG_TEST_NEW")
	if err := loadEnvFile(write(t, "# comment\n\nUG_TEST_NEW = \"a, b\"\nUG_TEST_SET=x\n")); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("UG_TEST_NEW") != "a, b" || os.Getenv("UG_TEST_SET") != "kept" {
		t.Error(os.Getenv("UG_TEST_NEW"), os.Getenv("UG_TEST_SET"))
	}
	for _, line := range []string{"UPTIMEGUARD_DENY 10.0.0.0/8", "export UPTIMEGUARD_DENY=10.0.0.0/8", "UPTIMEGUARD_DENNY=10.0.0.0/8"} {
		if err := loadEnvFile(write(t, line+"\n")); err == nil {
			t.Errorf("%q must not be ignored", line)
		}
	}
}

func TestLoad(t *testing.T) {
	root := t.TempDir()
	t.Setenv("UPTIMEGUARD_HOST_ROOT", root)
	if cfg, err := Load(); err != nil || cfg.HostRoot != "" || cfg.StateDir != defaultStateDir || cfg.Roots != nil {
		t.Errorf("without the mount: %+v, %v", cfg, err)
	}
	if err := os.Mkdir(filepath.Join(root, "etc"), 0o700); err != nil {
		t.Fatal(err)
	}
	if cfg, err := Load(); err != nil || cfg.HostRoot != root {
		t.Errorf("with the mount: %+v, %v", cfg, err)
	}
	// Whoever makes a mistake in a rule must notice it
	for name, value := range map[string]string{"UPTIMEGUARD_ALLOW": "10.0.0.0/33", "UPTIMEGUARD_DENY": "a*b", "UPTIMEGUARD_CA_FILE": write(t, "no certificate")} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, value)
			if _, err := Load(); err == nil {
				t.Error("was accepted")
			}
		})
	}
}
