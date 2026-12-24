package cli

import (
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	log.SetOutput(io.Discard)
	m.Run()
}

// output runs a command and returns what it prints.
func output(t *testing.T, args ...string) (string, error) {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = writer
	failed := Run(args)
	os.Stdout = stdout
	writer.Close()
	text, _ := io.ReadAll(reader)
	return string(text), failed
}

func TestCommandsWithoutThePlatform(t *testing.T) {
	t.Setenv("UPTIMEGUARD_STATE_DIR", t.TempDir())
	if text, err := output(t); err != nil || !strings.Contains(text, "add <address>") {
		t.Error(text, err)
	}
	if text, err := output(t, "version"); err != nil || text != "dev\n" {
		t.Error(text, err)
	}
	for wrong, reason := range map[string]string{
		"nonsense": "unknown command", "enroll --url http://example.com": "--token", "status": "not connected yet", "add": "usage:", "add tcp://db01:1": "not connected", "add db01": "full address",
	} {
		if _, err := output(t, strings.Fields(wrong)...); err == nil || !strings.Contains(err.Error(), reason) {
			t.Errorf("%s: %v, want %q", wrong, err, reason)
		}
	}
	if text, err := output(t, "test", "machine", "--timeout", "3s"); (err == nil) == (text == "") {
		t.Error(text, err)
	}
}

// TestManagement checks what the commands send and show.
func TestManagement(t *testing.T) {
	var sent []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodGet {
			sent = append(sent, r.Method+" "+r.URL.Path+" "+string(body))
		}
		switch {
		case r.URL.Path == "/agent-runner/status/":
			_, _ = w.Write([]byte(`{"name": "Office", "team": "Harbour", "monitors": 2, "local_management": false, "latest_version": "9.0.0"}`))
		case r.Method == http.MethodPost:
			_, _ = w.Write([]byte(`{"id": 5, "name": "Data", "check_interval": 120}`))
		case r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`[{"id": 3, "name": "Shop\u001b[2J", "url": "http://a", "check_interval": 30, "status": true, "uptime": 99.5, "last_checked": "x"},
				{"id": 4, "name": "twice", "url": "tcp://b:1", "check_interval": 60, "disabled": true}, {"id": 5, "name": "Twice", "url": "tcp://c:1", "check_interval": 60}]`))
		}
	}))
	defer server.Close()
	t.Setenv("UPTIMEGUARD_ALLOW_HTTP", "1")
	t.Setenv("UPTIMEGUARD_URL", server.URL)
	t.Setenv("UPTIMEGUARD_TOKEN", "upm_1")

	for _, test := range []struct{ command, shows, sends string }{
		{"status", "the latest is 9.0.0", ""},
		{"status", "only on the platform", ""},
		{"list", "3   up       Shop[2J  http://a   30s    99.50%", ""}, // nothing that controls the terminal
		{"list", "4   paused", ""},
		{"list", "5   pending", ""},
		{"add tcp://db01:5432 --name Data --every 2m --timeout 5s --failures 2", `Added "Data" with the id 5. It is checked every 2m`,
			`POST /agent-runner/monitors/ {"check_interval":120,"name":"Data","options":{},"retries":2,"timeout":5,"url":"tcp://db01:5432"}`},
		{"add https://nas --insecure --head", "Added", `POST /agent-runner/monitors/ {"http_method":"HEAD","name":"nas","options":{"verify_tls":false},"url":"https://nas"}`},
		{"add machine --name me --disk 85 --cpu 0", "Added", `POST /agent-runner/monitors/ {"name":"me","options":{"cpu":null,"disk":85,"memory":90},"url":"machine://local"}`},
		{"pause 3", "is paused", `PATCH /agent-runner/monitors/3/ {"disabled":true}`},
		{"resume 4", "is checked again", `PATCH /agent-runner/monitors/4/ {"disabled":false}`},
		{"remove 4 --yes", "was deleted", "DELETE /agent-runner/monitors/4/ "},
	} {
		sent = nil
		text, err := output(t, strings.Fields(test.command)...)
		if err != nil || !strings.Contains(text, test.shows) {
			t.Errorf("%s: %v\n%s", test.command, err, text)
		}
		if strings.Join(sent, "\n") != test.sends {
			t.Errorf("%s sent %q", test.command, sent)
		}
	}
	for _, wanted := range []string{"twice", "unknown"} { // several, none
		if _, err := output(t, "pause", wanted); err == nil {
			t.Error(wanted, "was accepted")
		}
	}
}
