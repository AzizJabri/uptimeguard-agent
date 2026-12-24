package main

import (
	"context"
	"errors"
	"log"
	"maps"
	"math/rand/v2"
	"net/http"
	"reflect"
	"runtime"
	"sync"
	"time"
)

const (
	jobsEvery       = 30 * time.Second
	statusEvery     = time.Minute
	resultsEvery    = 10 * time.Second
	certificateAge  = 12 * time.Hour // how often an unchanged certificate is reported
	maxParallel     = 50
	maxBatch        = 500
	maxWaiting      = 10_000 // results kept while the server can't be reached
	firstRetry      = 5 * time.Second
	lastRetry       = time.Minute
	refusedRetry    = time.Minute
	shutdownTimeout = 5 * time.Second
)

// Runner checks the monitors and keeps the platform informed.
type Runner struct {
	config  *Config
	server  *Server
	checker *Checker

	wake  chan struct{} // there is something to report at once
	slots chan struct{}

	mu       sync.Mutex
	monitors map[int64]*monitor
	waiting  []Result
}

type monitor struct {
	job         Job
	next        time.Time
	running     bool
	checked, up bool
	certificate *Certificate // last reported
	reportedAt  time.Time
}

func newRunner(config *Config, credentials Credentials) *Runner {
	return &Runner{
		config:   config,
		server:   &Server{url: credentials.URL, key: credentials.Key},
		checker:  &Checker{rules: config.rules, roots: config.roots, health: &Sampler{root: config.hostRoot}},
		wake:     make(chan struct{}, 1),
		slots:    make(chan struct{}, maxParallel),
		monitors: map[int64]*monitor{},
	}
}

func (r *Runner) run(ctx context.Context) {
	log.Printf("Agent %s started, server: %s", version, r.server.url)
	go r.checker.health.run(ctx)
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

// ── Checks ──────────────────────────────────────────────────────────────────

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
		go func(job Job) {
			defer func() { <-r.slots }()
			r.finish(ctx, m, job, r.checker.check(ctx, job))
		}(m.job)
	}
}

func (r *Runner) finish(ctx context.Context, m *monitor, job Job, result Result) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m.running = false
	// Stopped by us, or about an address that is no longer the right one
	if ctx.Err() != nil || r.monitors[job.ID] != m || m.job.URL != job.URL {
		return
	}
	changed := !m.checked || m.up != result.up()
	if changed {
		log.Printf("%s: %s", job.Name, result)
	}
	m.checked, m.up = true, result.up()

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
	if changed || !result.up() {
		select {
		case r.wake <- struct{}{}:
		default:
		}
	}
}

// trim drops the oldest results if there are too many. The caller holds mu.
func (r *Runner) trim() {
	if excess := len(r.waiting) - maxWaiting; excess > 0 {
		r.waiting = r.waiting[excess:]
	}
}

// setJobs takes over the list of monitors. New and changed ones are due at once.
func (r *Runner) setJobs(jobs []Job) {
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

// ── Communication ───────────────────────────────────────────────────────────

func (r *Runner) communicate(ctx context.Context) {
	var nextStatus, nextJobs, nextResults time.Time
	retry, failing := firstRetry, false
	for {
		now, err := time.Now(), error(nil)
		if !now.Before(nextStatus) {
			// First, because the version decides which monitors we get
			if err = r.server.sendStatus(ctx, r.describeMachine()); err == nil {
				nextStatus = now.Add(statusEvery)
			}
		}
		if err == nil && !now.Before(nextJobs) {
			var jobs []Job
			var changed bool
			if jobs, changed, err = r.server.jobs(ctx); err == nil {
				nextJobs = now.Add(jobsEvery)
				if changed {
					r.setJobs(jobs)
				}
			}
		}
		if err == nil {
			if err = r.report(ctx); err == nil {
				nextResults = now.Add(resultsEvery)
			}
		}
		if ctx.Err() != nil {
			return
		}

		if err == nil {
			if failing {
				log.Print("Connected again")
			}
			retry, failing = firstRetry, false
			next := nextStatus
			for _, at := range []time.Time{nextJobs, nextResults} {
				if at.Before(next) {
					next = at
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-r.wake:
			case <-time.After(time.Until(next)):
			}
			continue
		}

		if !failing {
			log.Printf("%v. Checks go on, trying again", err)
		}
		failing = true
		if !sleep(ctx, r.afterFailure(ctx, err, retry)) {
			return
		}
		retry = min(retry*2, lastRetry)
	}
}

// afterFailure reacts to an error and returns how long to wait.
func (r *Runner) afterFailure(ctx context.Context, err error, retry time.Duration) time.Duration {
	switch {
	case hasStatus(err, http.StatusUnauthorized):
		// This machine may have been connected again in the meantime
		if credentials, loadErr := r.config.credentials(ctx); loadErr == nil && credentials.Key != r.server.key {
			log.Print("Using the new key")
			r.server = &Server{url: credentials.URL, key: credentials.Key}
			return 0
		}
		return refusedRetry
	case hasStatus(err, http.StatusPaymentRequired):
		// The plan no longer includes this agent, so nobody would see the results
		r.server.jobsTag = ""
		r.setJobs(nil)
		r.mu.Lock()
		r.waiting = nil
		r.mu.Unlock()
		return refusedRetry
	}
	// Not all agents at once after an outage of the platform
	return retry/2 + rand.N(retry)
}

func sleep(ctx context.Context, duration time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(duration):
		return true
	}
}

// report sends all waiting results, the oldest first.
func (r *Runner) report(ctx context.Context) error {
	for {
		r.mu.Lock()
		batch := append([]Result(nil), r.waiting[:min(len(r.waiting), maxBatch)]...)
		r.waiting = r.waiting[len(batch):]
		r.mu.Unlock()
		if len(batch) == 0 {
			return nil
		}
		for i := range batch {
			// An age instead of a time: the clock of this machine may be wrong
			batch[i].Age = max(time.Since(batch[i].at).Seconds(), 0)
		}
		err := r.server.sendResults(ctx, batch)
		if hasStatus(err, http.StatusBadRequest) {
			log.Printf("The server refused %d result(s): %v", len(batch), err)
			continue
		}
		if err != nil {
			r.mu.Lock()
			r.waiting = append(batch, r.waiting...)
			r.trim()
			r.mu.Unlock()
			return err
		}
	}
}

func describeMachine(config *Config) Machine {
	return Machine{
		Version: version, Hostname: machineName(config.hostRoot), OS: systemName(config.hostRoot), Arch: runtime.GOARCH,
	}
}

func (r *Runner) describeMachine() Machine {
	machine := describeMachine(r.config)
	if health, err := r.checker.health.read(); err == nil {
		machine.Health = &health
	} else if !errors.Is(err, errNoHealth) {
		log.Printf("The state of the machine could not be read: %v", err)
	}
	return machine
}
