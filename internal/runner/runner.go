// Package runner checks the monitors on time and keeps the platform informed.
package runner

import (
	"context"
	"log"
	"maps"
	"reflect"
	"sync"
	"time"

	"github.com/AzizJabri/uptimeguard-agent/internal/api"
	"github.com/AzizJabri/uptimeguard-agent/internal/check"
	"github.com/AzizJabri/uptimeguard-agent/internal/config"
	"github.com/AzizJabri/uptimeguard-agent/internal/credentials"
	"github.com/AzizJabri/uptimeguard-agent/internal/machine"
	"github.com/AzizJabri/uptimeguard-agent/internal/version"
)

const (
	jobsEvery       = 30 * time.Second
	statusEvery     = time.Minute
	resultsEvery    = 10 * time.Second
	certificateAge  = 12 * time.Hour // how often an unchanged certificate is reported
	maxParallel     = 50
	maxBatch        = 500
	maxWaiting      = 10_000 // results kept while the server can't be reached
	refusedRetry    = time.Minute
	recheckAfter    = 30 * time.Second // like RECHECK_AFTER of the platform
	shutdownTimeout = 5 * time.Second
)

// Runner checks the monitors and keeps the platform informed.
type Runner struct {
	config  *config.Config
	client  *api.Client
	checker *check.Checker
	health  *machine.Sampler

	wake  chan struct{} // there is something to report at once
	slots chan struct{}

	mu       sync.Mutex
	monitors map[int64]*monitor
	waiting  []check.Result
}

type monitor struct {
	job         check.Job
	next        time.Time
	running     bool
	checked, up bool
	failures    int                // in a row
	certificate *check.Certificate // last reported
	reportedAt  time.Time
}

// New prepares a runner; Run starts it.
func New(cfg *config.Config, current credentials.Credentials) *Runner {
	health := machine.NewSampler(cfg.HostRoot)
	return &Runner{
		config:   cfg,
		client:   newClient(current),
		checker:  check.New(cfg.Rules, cfg.Roots, health),
		health:   health,
		wake:     make(chan struct{}, 1),
		slots:    make(chan struct{}, maxParallel),
		monitors: map[int64]*monitor{},
	}
}

func newClient(current credentials.Credentials) *api.Client {
	return &api.Client{URL: current.URL, Key: current.Key}
}

// Run checks and reports until ctx ends.
func (r *Runner) Run(ctx context.Context) {
	log.Printf("Agent %s started, server: %s", version.Version, r.client.URL)
	go r.health.Run(ctx)
	go r.schedule(ctx)
	r.communicate(ctx)

	// Whatever was measured before the end still counts
	final, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := r.report(final); err != nil {
		log.Printf("The last results could not be sent: %v", err)
	}
	log.Print("Agent stopped")
}

func (r *Runner) schedule(ctx context.Context) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.startDue(ctx, time.Now())
		}
	}
}

func (r *Runner) startDue(ctx context.Context, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, m := range r.monitors {
		if m.running || now.Before(m.next) {
			continue
		}
		select {
		case r.slots <- struct{}{}:
		default:
			return // all slots are taken, try again in a moment
		}
		interval := time.Duration(max(m.job.Interval, 1)) * time.Second
		// Keep the rhythm, but don't catch up on checks that were missed
		if m.next = m.next.Add(interval); m.next.Before(now) {
			m.next = now.Add(interval)
		}
		m.running = true
		go func(job check.Job) {
			defer func() { <-r.slots }()
			r.finish(ctx, m, job, r.checker.Check(ctx, job))
		}(m.job)
	}
}

func (r *Runner) finish(ctx context.Context, m *monitor, job check.Job, result check.Result) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m.running = false
	// Stopped by us, or about an address that is no longer the right one
	if ctx.Err() != nil || r.monitors[job.ID] != m || m.job.URL != job.URL {
		return
	}
	changed := !m.checked || m.up != result.Up()
	if changed {
		log.Printf("%s: %s", job.Name, result)
	}
	m.checked, m.up = true, result.Up()
	m.planRecheck(time.Now())

	if certificate := result.Certificate; certificate != nil {
		if m.certificate != nil && *m.certificate == *certificate && time.Since(m.reportedAt) < certificateAge {
			result.Certificate = nil
		} else {
			m.certificate, m.reportedAt = certificate, time.Now()
		}
	}
	r.waiting = append(r.waiting, result)
	r.trim()
	// The platform counts failures in a row before it alerts, so each is urgent
	if changed || !result.Up() {
		select {
		case r.wake <- struct{}{}:
		default:
		}
	}
}

// planRecheck brings the next check forward while a failure isn't confirmed.
// Otherwise an alert would take several intervals. The caller holds mu.
func (m *monitor) planRecheck(now time.Time) {
	if m.up {
		m.failures = 0
		return
	}
	m.failures++
	// The use of the processor is an average over a minute, so quick checks
	// would count the same short peak several times
	if m.failures >= m.job.Retries || m.job.IsMachine() {
		return
	}
	if soon := now.Add(recheckAfter); soon.Before(m.next) {
		m.next = soon
	}
}

// trim drops the oldest results if there are too many. The caller holds mu.
func (r *Runner) trim() {
	if excess := len(r.waiting) - maxWaiting; excess > 0 {
		r.waiting = r.waiting[excess:]
	}
}

// setJobs takes over the list of monitors. New and changed ones are due at once.
func (r *Runner) setJobs(jobs []check.Job) {
	r.mu.Lock()
	defer r.mu.Unlock()
	updated := make(map[int64]*monitor, len(jobs))
	for _, job := range jobs {
		known := r.monitors[job.ID]
		if known == nil || known.job.URL != job.URL {
			updated[job.ID] = &monitor{job: job}
			continue
		}
		if !reflect.DeepEqual(known.job, job) {
			known.job, known.next = job, time.Time{}
		}
		updated[job.ID] = known
	}
	if len(jobs) != len(r.monitors) || !maps.EqualFunc(updated, r.monitors, func(a, b *monitor) bool { return a == b }) {
		log.Printf("Watching %d monitor(s)", len(jobs))
	}
	r.monitors = updated
}
