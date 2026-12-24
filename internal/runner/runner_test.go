package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/AzizJabri/uptimeguard-agent/internal/api"
	"github.com/AzizJabri/uptimeguard-agent/internal/check"
	"github.com/AzizJabri/uptimeguard-agent/internal/config"
	"github.com/AzizJabri/uptimeguard-agent/internal/credentials"
	"github.com/AzizJabri/uptimeguard-agent/internal/platformtest"
)

func TestMain(m *testing.M) {
	log.SetOutput(io.Discard)
	m.Run()
}

func testConfig(t *testing.T) *config.Config {
	return &config.Config{StateDir: t.TempDir(), HostRoot: "/"}
}

func TestRun(t *testing.T) {
	platform, target := platformtest.New(t), httptest.NewServer(http.NotFoundHandler())
	defer target.Close()
	platform.Jobs = `[{"id":1,"name":"a","url":"` + target.URL + `","check_interval":60,"timeout":5,"http_method":"GET"}]`
	r := New(testConfig(t), credentials.Credentials{URL: platform.URL, Key: platform.Key})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()

	deadline := time.Now().Add(8 * time.Second)
	for received := 0; received == 0 && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		platform.Do(func() { received = len(platform.Results) })
	}
	cancel()
	<-done
	if len(platform.Results) != 1 || platform.Results[0].StatusCode != 404 || platform.Results[0].Age > 5 {
		t.Errorf("results: %+v", platform.Results)
	}
	if len(platform.Statuses) != 1 || platform.Statuses[0].Hostname == "" || platform.Statuses[0].Health == nil || platform.Statuses[0].Version != "dev" {
		t.Errorf("statuses: %+v", platform.Statuses)
	}
}

func result(id int64, code int, ago time.Duration) check.Result {
	return check.Result{SiteID: id, StatusCode: code, At: time.Now().Add(-ago)}
}

func TestResultsWaitForThePlatform(t *testing.T) {
	platform := platformtest.New(t)
	r := New(testConfig(t), credentials.Credentials{URL: platform.URL, Key: platform.Key})
	for i := range maxWaiting + 700 {
		r.waiting = append(r.waiting, result(int64(i), 200, time.Hour))
	}
	r.trim()
	for _, code := range []int{500, 429, 401} {
		platform.Answer = code
		if err := r.report(context.Background()); !api.HasStatus(err, code) || len(r.waiting) != maxWaiting {
			t.Fatal(code, err, len(r.waiting))
		}
	}
	platform.Answer = 0
	if err := r.report(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(platform.Results) != maxWaiting || platform.Results[0].SiteID != 700 || platform.Results[maxWaiting-1].SiteID != maxWaiting+699 {
		t.Error("the newest results should have arrived in order, got", len(platform.Results))
	}
	if age := platform.Results[0].Age; age < 3600 || age > 3700 {
		t.Error("age", age)
	}

	platform.Answer = 400 // sending these again would never help
	r.waiting = []check.Result{result(1, 200, 0)}
	if err := r.report(context.Background()); err != nil || len(r.waiting) != 0 {
		t.Error(err, len(r.waiting))
	}
}

func TestSchedule(t *testing.T) {
	r := New(testConfig(t), credentials.Credentials{})
	job := check.Job{ID: 1, URL: "tcp://a:1", Interval: 60}
	r.setJobs([]check.Job{job})
	first := r.monitors[1]
	first.next = time.Now().Add(time.Hour)
	r.setJobs([]check.Job{job})
	if r.monitors[1] != first || first.next.IsZero() {
		t.Error("an unchanged monitor keeps its schedule")
	}
	job.Interval = 30
	if r.setJobs([]check.Job{job}); r.monitors[1] != first || !first.next.IsZero() {
		t.Error("a changed monitor is due at once")
	}

	moved := job
	moved.URL = "tcp://b:1"
	r.setJobs([]check.Job{moved})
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
	r := New(testConfig(t), credentials.Credentials{})
	job := check.Job{ID: 1, URL: "tcp://a:1"}
	r.setJobs([]check.Job{job})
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
	r := New(testConfig(t), credentials.Credentials{})
	job := check.Job{ID: 1, URL: "https://a"}
	r.setJobs([]check.Job{job})
	expires := time.Now().Add(time.Hour)
	for i, step := range []struct {
		valid, sent bool
	}{{true, true}, {true, false}, {false, true}, {false, false}} {
		res := result(1, 200, 0)
		res.Certificate = &check.Certificate{ExpiresAt: expires, Valid: step.valid}
		r.finish(context.Background(), r.monitors[1], job, res)
		if sent := r.waiting[i].Certificate != nil; sent != step.sent {
			t.Error("step", i, sent)
		}
	}
}

func TestReactionToErrors(t *testing.T) {
	platform, cfg := platformtest.New(t), testConfig(t)
	store := func(key string) {
		data := fmt.Sprintf(`{"url": %q, "key": %q}`, platform.URL, key)
		if err := os.WriteFile(filepath.Join(cfg.StateDir, "agent.json"), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	store("upm_1")
	r := New(cfg, credentials.Credentials{URL: platform.URL, Key: "upm_1"})
	unauthorized := &api.StatusError{Code: 401}
	if wait := r.afterFailure(context.Background(), unauthorized, time.Second); wait != refusedRetry || r.client.Key != "upm_1" {
		t.Error(wait)
	}
	store("upm_2")
	if wait := r.afterFailure(context.Background(), unauthorized, time.Second); wait != 0 || r.client.Key != "upm_2" {
		t.Error("the key of a new setup should be used without a restart", wait)
	}

	r.setJobs([]check.Job{{ID: 1}})
	r.waiting = []check.Result{{}}
	if r.afterFailure(context.Background(), &api.StatusError{Code: 402}, time.Second); len(r.monitors)+len(r.waiting) != 0 {
		t.Error("checks go on although the plan has ended")
	}
	for range 100 {
		if wait := r.afterFailure(context.Background(), errors.New("x"), 10*time.Second); wait < 5*time.Second || wait > 15*time.Second {
			t.Error(wait)
		}
	}
}
