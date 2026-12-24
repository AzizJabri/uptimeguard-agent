package runner

import (
	"context"
	"errors"
	"log"
	"math/rand/v2"
	"net/http"
	"time"

	"github.com/AzizJabri/uptimeguard-agent/internal/api"
	"github.com/AzizJabri/uptimeguard-agent/internal/check"
	"github.com/AzizJabri/uptimeguard-agent/internal/credentials"
	"github.com/AzizJabri/uptimeguard-agent/internal/machine"
	"github.com/AzizJabri/uptimeguard-agent/internal/retry"
)

func (r *Runner) communicate(ctx context.Context) {
	var nextStatus, nextJobs, nextResults time.Time
	wait, failing := retry.First, false
	for {
		now, err := time.Now(), error(nil)
		if !now.Before(nextStatus) {
			// First, so that the page shows the machine at once
			if err = r.client.SendStatus(ctx, r.describeMachine()); err == nil {
				nextStatus = now.Add(statusEvery)
			}
		}
		if err == nil && !now.Before(nextJobs) {
			var jobs []check.Job
			var changed bool
			if jobs, changed, err = r.client.Jobs(ctx); err == nil {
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
			wait, failing = retry.First, false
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
		if !retry.Sleep(ctx, r.afterFailure(ctx, err, wait)) {
			return
		}
		wait = retry.Next(wait)
	}
}

// afterFailure reacts to an error and returns how long to wait.
func (r *Runner) afterFailure(ctx context.Context, err error, wait time.Duration) time.Duration {
	switch {
	case api.HasStatus(err, http.StatusUnauthorized):
		// This machine may have been connected again in the meantime
		if current, loadErr := credentials.Current(ctx, r.config); loadErr == nil && current.Key != r.client.Key {
			log.Print("Using the new key")
			r.client = newClient(current)
			return 0
		}
		return refusedRetry
	case api.HasStatus(err, http.StatusPaymentRequired):
		// The plan no longer includes this agent, so nobody would see the results
		r.client.ForgetJobs()
		r.setJobs(nil)
		r.mu.Lock()
		r.waiting = nil
		r.mu.Unlock()
		return refusedRetry
	}
	// Not all agents at once after an outage of the platform
	return wait/2 + rand.N(wait)
}

// report sends all waiting results, the oldest first.
func (r *Runner) report(ctx context.Context) error {
	for {
		r.mu.Lock()
		batch := append([]check.Result(nil), r.waiting[:min(len(r.waiting), maxBatch)]...)
		r.waiting = r.waiting[len(batch):]
		r.mu.Unlock()
		if len(batch) == 0 {
			return nil
		}
		for i := range batch {
			// An age instead of a time: the clock of this machine may be wrong
			batch[i].Age = max(time.Since(batch[i].At).Seconds(), 0)
		}
		err := r.client.SendResults(ctx, batch)
		if api.HasStatus(err, http.StatusBadRequest) {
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

func (r *Runner) describeMachine() machine.Info {
	info := machine.Describe(r.config.HostRoot)
	if health, err := r.health.Read(); err == nil {
		info.Health = &health
	} else if !errors.Is(err, machine.ErrNotVisible) {
		log.Printf("The state of the machine could not be read: %v", err)
	}
	return info
}
