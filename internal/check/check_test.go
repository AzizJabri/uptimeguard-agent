package check

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AzizJabri/uptimeguard-agent/internal/machine"
	"github.com/AzizJabri/uptimeguard-agent/internal/rules"
)

func TestMain(m *testing.M) {
	log.SetOutput(io.Discard)
	m.Run()
}

func newChecker(t *testing.T) *Checker {
	t.Helper()
	none, err := rules.Parse("", "")
	if err != nil {
		t.Fatal(err)
	}
	return New(none, nil, machine.NewSampler("/"))
}

func checkOnce(c *Checker, url string, options Options) Result {
	return c.Check(context.Background(), Job{ID: 7, URL: url, Timeout: 1, Options: options})
}

func closedPort(t *testing.T) string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().String()
}

func TestHTTP(t *testing.T) {
	var method, agent string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, agent = r.Method, r.UserAgent()
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/broken", http.StatusFound)
		case "/broken":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/slow":
			select {
			case <-r.Context().Done():
			case <-time.After(3 * time.Second):
			}
		case "/endless": // headers in time, but the body never ends
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}
	}))
	defer server.Close()
	c := newChecker(t)
	for _, test := range []struct {
		path  string
		code  int
		error string
	}{
		{"/", 200, ""}, {"/redirect", 302, ""}, {"/broken", 503, "HTTP 503"}, {"/slow", -1, "Timed out"}, {"/endless", 200, ""},
	} {
		result := checkOnce(c, server.URL+test.path, Options{})
		if result.StatusCode != test.code || result.Error != test.error || result.Up() != (test.error == "") || result.SiteID != 7 {
			t.Errorf("%s: %+v", test.path, result)
		}
		if (result.ResponseTime < 0) != (test.code < 0) {
			t.Errorf("%s: response time %v", test.path, result.ResponseTime)
		}
	}
	if method != "GET" || agent != "UptimeGuard-Agent/dev" {
		t.Error(method, agent)
	}
	if c.Check(context.Background(), Job{URL: server.URL, Timeout: 1, Method: "HEAD"}); method != "HEAD" {
		t.Error(method)
	}
}

func TestFailuresAreExplained(t *testing.T) {
	plain := httptest.NewServer(http.NotFoundHandler())
	defer plain.Close()
	c := newChecker(t)
	for url, want := range map[string]string{
		"http://" + closedPort(t):                        "Connection refused",
		"tcp://" + closedPort(t):                         "Connection refused",
		"http://name.invalid/":                           "The host name could not be resolved",
		"ping://name.invalid":                            "The host name could not be resolved",
		"http://169.254.169.254/":                        "Blocked by the rules on the agent's machine",
		"tcp://169.254.169.254:1":                        "Blocked by the rules on the agent's machine",
		"ping://169.254.169.254":                         "Blocked by the rules on the agent's machine",
		"ftp://db01/":                                    "This agent doesn't know this kind of monitor, please update it",
		"http://[bad":                                    "Connection failed",
		"tcp://db01":                                     "Connection failed",
		strings.Replace(plain.URL, "http:", "https:", 1): "TLS certificate or handshake error",
	} {
		if result := checkOnce(c, url, Options{}); result.Error != want || result.Up() {
			t.Errorf("%s: %+v, want %q", url, result, want)
		}
	}
}

func TestCertificates(t *testing.T) {
	server := httptest.NewUnstartedServer(http.NotFoundHandler())
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	yes, no := true, false

	untrusted := checkOnce(newChecker(t), server.URL, Options{VerifyTLS: &yes})
	if untrusted.Up() || untrusted.Error != "The certificate is not trusted" || untrusted.Certificate == nil || untrusted.Certificate.Valid {
		t.Errorf("%+v", untrusted)
	}
	accepted := checkOnce(newChecker(t), server.URL, Options{VerifyTLS: &no})
	if accepted.StatusCode != 404 || !accepted.Certificate.Valid || accepted.Certificate.Issuer != "Acme Co" ||
		!accepted.Certificate.ExpiresAt.Equal(server.Certificate().NotAfter) {
		t.Errorf("%+v", accepted)
	}

	trusting := newChecker(t)
	trusting.roots = x509.NewCertPool()
	trusting.roots.AddCert(server.Certificate())
	if result := checkOnce(trusting, server.URL, Options{}); result.StatusCode != 404 || !result.Certificate.Valid {
		t.Errorf("%+v", result)
	}
	otherName := strings.Replace(server.URL, "127.0.0.1", "localhost", 1)
	if result := checkOnce(trusting, otherName, Options{}); result.Error != "The certificate belongs to another host name" {
		t.Errorf("%+v", result)
	}
}

func TestTCPAndPing(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	for _, url := range []string{"tcp://" + listener.Addr().String(), "ping://127.0.0.1", "ping://localhost"} {
		if result := checkOnce(newChecker(t), url, Options{}); result.StatusCode != 0 || result.ResponseTime < 0 || !result.Up() || result.Error != "" {
			t.Errorf("%s: %+v", url, result)
		}
	}
	started := time.Now()
	if result := checkOnce(newChecker(t), "ping://192.0.2.1", Options{}); result.Up() || time.Since(started) > 3*time.Second {
		t.Errorf("an address without a machine: %+v after %v", result, time.Since(started))
	}
}

func TestMachine(t *testing.T) {
	zero, all := 0.0, 101.0
	if result := checkOnce(newChecker(t), "machine://x", Options{Limits: machine.Limits{Memory: &all}}); !result.Up() || result.ResponseTime != -1 {
		t.Errorf("%+v", result)
	}
	if result := checkOnce(newChecker(t), "machine://x", Options{Limits: machine.Limits{Memory: &zero}}); result.Up() || !strings.HasPrefix(result.Error, "Memory is ") {
		t.Errorf("%+v", result)
	}
	hidden := New(rules.Rules{}, nil, machine.NewSampler(""))
	if result := checkOnce(hidden, "machine://x", Options{}); result.Up() || !strings.Contains(result.Error, "/host") {
		t.Errorf("%+v", result)
	}
}

func TestJobFormat(t *testing.T) {
	var job Job
	if err := json.Unmarshal([]byte(`{"id": 1, "url": "machine://a", "options": {"cpu": 90, "memory": null, "verify_tls": false}, "new": 1}`), &job); err != nil {
		t.Fatal(err)
	}
	if *job.Options.CPU != 90 || job.Options.Memory != nil || *job.Options.VerifyTLS {
		t.Errorf("%+v", job)
	}
}

// A server that accepts connections and never says anything. The transport
// keeps on connecting after a check has ended, so without a limit every check
// would leave a connection behind.
func TestHandshakeThatNeverEnds(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	closed := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, err = io.Copy(io.Discard, conn) // until the agent hangs up
		closed <- err
	}()
	if result := checkOnce(newChecker(t), "https://"+listener.Addr().String(), Options{}); result.Error != "Timed out" {
		t.Errorf("%+v", result)
	}
	if err := <-closed; err != nil {
		t.Errorf("the connection stays open: %v", err)
	}
}
