package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakePlatform answers like the real one and remembers what it was told.
type fakePlatform struct {
	*httptest.Server
	mu        sync.Mutex
	key       string
	token     string
	jobs      string
	answer    int // instead of the normal answer, if not 0
	statuses  []Machine
	results   []Result
	unchanged int
}

func newPlatform(t *testing.T) *fakePlatform {
	t.Setenv("UPTIMEGUARD_ALLOW_HTTP", "1")
	p := &fakePlatform{key: "upm_1", token: "enr_1", jobs: "[]"}
	p.Server = httptest.NewServer(p)
	t.Cleanup(p.Close)
	return p
}

func (p *fakePlatform) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	reply := func(code int, body string) { w.WriteHeader(code); _, _ = w.Write([]byte(body)) }
	if p.answer != 0 {
		reply(p.answer, `{"detail": "No."}`)
		return
	}
	if r.URL.Path == "/agent-runner/enroll/" {
		var body struct{ Token, Hostname string }
		if json.NewDecoder(r.Body).Decode(&body); p.token == "" || body.Token != p.token || body.Hostname == "" {
			reply(400, `{"detail": "The token was already used or has expired."}`)
			return
		}
		p.token = ""
		reply(201, `{"key": "`+p.key+`", "agent": {"name": "office"}}`)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+p.key {
		reply(401, `{"detail": "Invalid or revoked agent key."}`)
		return
	}
	switch r.URL.Path {
	case "/agent-runner/status/":
		var machine Machine
		_ = json.NewDecoder(r.Body).Decode(&machine)
		p.statuses = append(p.statuses, machine)
		reply(200, "{}")
	case "/agent-runner/jobs/":
		tag := `"` + p.jobs + `"`
		if r.Header.Get("If-None-Match") == tag {
			p.unchanged++
			reply(304, "")
			return
		}
		w.Header().Set("ETag", tag)
		reply(200, p.jobs)
	case "/agent-runner/results/":
		var results []Result
		_ = json.NewDecoder(r.Body).Decode(&results)
		p.results = append(p.results, results...)
		reply(200, "{}")
	default:
		reply(404, "")
	}
}

func (p *fakePlatform) set(change func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	change()
}

func testConfig(t *testing.T) *Config {
	return &Config{stateDir: t.TempDir(), hostRoot: "/", rules: mustRules(t, "", "")}
}

func TestRun(t *testing.T) {
	platform, target := newPlatform(t), httptest.NewServer(http.NotFoundHandler())
	defer target.Close()
	platform.jobs = `[{"id":1,"name":"a","url":"` + target.URL + `","check_interval":60,"timeout":5,"http_method":"GET"}]`
	r := newRunner(testConfig(t), Credentials{URL: platform.URL, Key: platform.key})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.run(ctx); close(done) }()

	deadline := time.Now().Add(8 * time.Second)
	for received := 0; received == 0 && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		platform.set(func() { received = len(platform.results) })
	}
	cancel()
	<-done
	if len(platform.results) != 1 || platform.results[0].StatusCode != 404 || platform.results[0].Age > 5 {
		t.Errorf("results: %+v", platform.results)
	}
	if len(platform.statuses) != 1 || platform.statuses[0].Hostname == "" || platform.statuses[0].Health == nil || platform.statuses[0].Version != "dev" {
		t.Errorf("statuses: %+v", platform.statuses)
	}
}

func result(id int64, code int, ago time.Duration) Result {
	return Result{SiteID: id, StatusCode: code, at: time.Now().Add(-ago)}
}

func TestResultsWaitForThePlatform(t *testing.T) {
	platform := newPlatform(t)
	r := newRunner(testConfig(t), Credentials{URL: platform.URL, Key: platform.key})
	for i := range maxWaiting + 700 {
		r.waiting = append(r.waiting, result(int64(i), 200, time.Hour))
	}
	r.trim()
	for _, code := range []int{500, 429, 401} {
		platform.answer = code
		if err := r.report(context.Background()); !hasStatus(err, code) || len(r.waiting) != maxWaiting {
			t.Fatal(code, err, len(r.waiting))
		}
	}
	platform.answer = 0
	if err := r.report(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(platform.results) != maxWaiting || platform.results[0].SiteID != 700 || platform.results[maxWaiting-1].SiteID != maxWaiting+699 {
		t.Error("the newest results should have arrived in order, got", len(platform.results))
	}
	if age := platform.results[0].Age; age < 3600 || age > 3700 {
		t.Error("age", age)
	}

	platform.answer = 400 // sending these again would never help
	r.waiting = []Result{result(1, 200, 0)}
	if err := r.report(context.Background()); err != nil || len(r.waiting) != 0 {
		t.Error(err, len(r.waiting))
	}
}

func TestJobsAreKeptUntilTheyChange(t *testing.T) {
	platform := newPlatform(t)
	platform.jobs = `[{"id":1,"url":"tcp://a:1","check_interval":60}]`
	server := &Server{url: platform.URL, key: platform.key}
	for _, want := range []bool{true, false} {
		if jobs, changed, err := server.jobs(context.Background()); err != nil || changed != want || changed != (len(jobs) == 1) {
			t.Error(jobs, changed, err)
		}
	}
}

func TestSchedule(t *testing.T) {
	r := newRunner(testConfig(t), Credentials{})
	job := Job{ID: 1, URL: "tcp://a:1", Interval: 60}
	r.setJobs([]Job{job})
	first := r.monitors[1]
	first.next = time.Now().Add(time.Hour)
	r.setJobs([]Job{job})
	if r.monitors[1] != first || first.next.IsZero() {
		t.Error("an unchanged monitor keeps its schedule")
	}
	job.Interval = 30
	if r.setJobs([]Job{job}); r.monitors[1] != first || !first.next.IsZero() {
		t.Error("a changed monitor is due at once")
	}

	moved := job
	moved.URL = "tcp://b:1"
	r.setJobs([]Job{moved})
	r.finish(context.Background(), first, job, result(1, 200, 0))
	if len(r.waiting) != 0 {
		t.Error("a result for the previous address must not count")
	}
	r.setJobs(nil)
	r.finish(context.Background(), first, moved, result(1, 200, 0))
	if len(r.waiting) != 0 || len(r.monitors) != 0 {
		t.Error("a result of a deleted monitor must not count")
	}
}

func TestReportingAtOnce(t *testing.T) {
	r := newRunner(testConfig(t), Credentials{})
	job := Job{ID: 1, URL: "tcp://a:1"}
	r.setJobs([]Job{job})
	for i, step := range []struct {
		code   int
		urgent bool
	}{{200, true}, {200, false}, {-1, true}, {-1, true}, {200, true}, {200, false}} {
		r.finish(context.Background(), r.monitors[1], job, result(1, step.code, 0))
		select {
		case <-r.wake:
			if !step.urgent {
				t.Error("step", i, "can wait")
			}
		default:
			if step.urgent {
				t.Error("step", i, "is urgent")
			}
		}
	}
}

func TestCertificatesAreReportedWhenTheyChange(t *testing.T) {
	r := newRunner(testConfig(t), Credentials{})
	job := Job{ID: 1, URL: "https://a"}
	r.setJobs([]Job{job})
	expires := time.Now().Add(time.Hour)
	for i, step := range []struct {
		valid, sent bool
	}{{true, true}, {true, false}, {false, true}, {false, false}} {
		res := result(1, 200, 0)
		res.Certificate = &Certificate{ExpiresAt: expires, Valid: step.valid}
		r.finish(context.Background(), r.monitors[1], job, res)
		if sent := r.waiting[i].Certificate != nil; sent != step.sent {
			t.Error("step", i, sent)
		}
	}
}

func TestReactionToErrors(t *testing.T) {
	platform, config := newPlatform(t), testConfig(t)
	if err := config.saveCredentials(Credentials{URL: platform.URL, Key: "upm_1"}); err != nil {
		t.Fatal(err)
	}
	r := newRunner(config, Credentials{URL: platform.URL, Key: "upm_1"})
	unauthorized := &StatusError{Code: 401}
	if wait := r.afterFailure(context.Background(), unauthorized, time.Second); wait != refusedRetry || r.server.key != "upm_1" {
		t.Error(wait)
	}
	_ = config.saveCredentials(Credentials{URL: platform.URL, Key: "upm_2"})
	if wait := r.afterFailure(context.Background(), unauthorized, time.Second); wait != 0 || r.server.key != "upm_2" {
		t.Error("the key of a new setup should be used without a restart", wait)
	}

	r.setJobs([]Job{{ID: 1}})
	r.waiting = []Result{{}}
	if r.afterFailure(context.Background(), &StatusError{Code: 402}, time.Second); len(r.monitors)+len(r.waiting) != 0 {
		t.Error("checks go on although the plan has ended")
	}
	for range 100 {
		if wait := r.afterFailure(context.Background(), errors.New("x"), 10*time.Second); wait < 5*time.Second || wait > 15*time.Second {
			t.Error(wait)
		}
	}
}

func TestSetup(t *testing.T) {
	platform, config, ctx := newPlatform(t), testConfig(t), context.Background()
	if _, err := config.credentials(ctx); !errors.Is(err, errNotConnected) {
		t.Error(err)
	}
	if err := run([]string{"enroll", "--url", "http://example.com"}); err == nil {
		t.Error("a token is required")
	}

	t.Setenv("UPTIMEGUARD_URL", platform.URL+"/")
	t.Setenv("UPTIMEGUARD_TOKEN", "enr_1")
	first, err := config.credentials(ctx)
	if err != nil || first.Key != "upm_1" || first.URL != platform.URL {
		t.Fatal(first, err)
	}
	info, _ := os.Stat(config.credentialsPath())
	if info.Mode().Perm() != 0o600 {
		t.Error(info.Mode())
	}
	if stored, _ := os.ReadFile(config.credentialsPath()); strings.Contains(string(stored), "enr_1") {
		t.Error("the setup token was stored")
	}
	// A container starts again with the same, used token
	if again, err := config.credentials(ctx); err != nil || again != first {
		t.Error(again, err)
	}
	// An invalid new token doesn't break a working agent
	t.Setenv("UPTIMEGUARD_TOKEN", "enr_wrong")
	if kept, err := config.credentials(ctx); err != nil || kept != first {
		t.Error(kept, err)
	}
	platform.key, platform.token = "upm_2", "enr_2"
	t.Setenv("UPTIMEGUARD_TOKEN", "enr_2")
	if moved, err := config.credentials(ctx); err != nil || moved.Key != "upm_2" {
		t.Error(moved, err)
	}
	t.Setenv("UPTIMEGUARD_TOKEN", "upm_direct")
	if direct, err := config.credentials(ctx); err != nil || direct.Key != "upm_direct" {
		t.Error(direct, err)
	}
}

func TestTokenIsNotWasted(t *testing.T) {
	if os.Geteuid() == 0 {
		// root may write everywhere, so use something that is no directory
		config := &Config{stateDir: write(t, "")}
		platform := newPlatform(t)
		if _, _, err := config.connect(context.Background(), platform.URL, "enr_1"); err == nil || platform.token == "" {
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

func TestKeyIsNotSentElsewhere(t *testing.T) {
	stolen := false
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { stolen = true }))
	defer other.Close()
	redirecting := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	defer redirecting.Close()
	server := &Server{url: redirecting.URL, key: "upm_1"}
	if err := server.sendStatus(context.Background(), Machine{}); !hasStatus(err, 307) || stolen {
		t.Error(err, stolen)
	}
}

func TestReadDetail(t *testing.T) {
	for body, want := range map[string]string{
		`{"detail": "No."}`: "No.", `{"url": ["Bad."], "name": ["Missing."]}`: "name: Missing. url: Bad.", `{"url": ["Bad."]}`: "Bad.", `<html>`: "", `[]`: "",
	} {
		if got := readDetail([]byte(body)); got != want {
			t.Errorf("%s: %q", body, got)
		}
	}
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
	if err := loadEnvFile(write(t, "UPTIMEGUARD_DENY 10.0.0.0/8\n")); err == nil {
		t.Error("a broken rule must not be ignored")
	}
}
