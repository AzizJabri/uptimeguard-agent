// Package platformtest is a stand-in for the platform in tests.
package platformtest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/AzizJabri/uptimeguard-agent/internal/check"
	"github.com/AzizJabri/uptimeguard-agent/internal/machine"
)

// Platform answers like the real one and remembers what it was told. Hold the
// lock, or use Do, while something else talks to it.
type Platform struct {
	*httptest.Server
	mu sync.Mutex

	Key       string
	Token     string // accepted once
	Jobs      string
	Answer    int // instead of the normal answer, if not 0
	Statuses  []machine.Info
	Results   []check.Result
	Unchanged int // how often the jobs were already known
}

func New(t *testing.T) *Platform {
	t.Setenv("UPTIMEGUARD_ALLOW_HTTP", "1")
	p := &Platform{Key: "upm_1", Token: "enr_1", Jobs: "[]"}
	p.Server = httptest.NewServer(p)
	t.Cleanup(p.Close)
	return p
}

// Do reads or changes the platform while the agent is running.
func (p *Platform) Do(action func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	action()
}

func (p *Platform) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	reply := func(code int, body string) { w.WriteHeader(code); _, _ = w.Write([]byte(body)) }
	if p.Answer != 0 {
		reply(p.Answer, `{"detail": "No."}`)
		return
	}
	if r.URL.Path == "/agent-runner/enroll/" {
		var body struct{ Token, Hostname string }
		if json.NewDecoder(r.Body).Decode(&body); p.Token == "" || body.Token != p.Token || body.Hostname == "" {
			reply(400, `{"detail": "The token was already used or has expired."}`)
			return
		}
		p.Token = ""
		reply(201, `{"key": "`+p.Key+`", "agent": {"name": "office"}}`)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+p.Key {
		reply(401, `{"detail": "Invalid or revoked agent key."}`)
		return
	}
	switch r.URL.Path {
	case "/agent-runner/status/":
		var info machine.Info
		_ = json.NewDecoder(r.Body).Decode(&info)
		p.Statuses = append(p.Statuses, info)
		reply(200, "{}")
	case "/agent-runner/jobs/":
		tag := `"` + p.Jobs + `"`
		if r.Header.Get("If-None-Match") == tag {
			p.Unchanged++
			reply(304, "")
			return
		}
		w.Header().Set("ETag", tag)
		reply(200, p.Jobs)
	case "/agent-runner/results/":
		var results []check.Result
		_ = json.NewDecoder(r.Body).Decode(&results)
		p.Results = append(p.Results, results...)
		reply(200, "{}")
	default:
		reply(404, "")
	}
}
