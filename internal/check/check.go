// Package check finds out whether a service is up.
package check

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strings"
	"time"

	"github.com/AzizJabri/uptimeguard-agent/internal/machine"
	"github.com/AzizJabri/uptimeguard-agent/internal/rules"
)

// Job is a monitor, as the platform describes it.
type Job struct {
	ID       int64   `json:"id"`
	Name     string  `json:"name"`
	URL      string  `json:"url"`
	Interval int     `json:"check_interval"` // seconds
	Retries  int     `json:"retries"`        // failures in a row before the platform alerts
	Timeout  int     `json:"timeout"`        // seconds
	Method   string  `json:"http_method"`
	Options  Options `json:"options"`
}

// IsMachine tells whether the job is about the machine itself, not a service.
func (j Job) IsMachine() bool { return strings.HasPrefix(strings.ToLower(j.URL), "machine:") }

// Options depend on the kind of monitor.
type Options struct {
	VerifyTLS *bool `json:"verify_tls,omitempty"`
	// Limits of a machine monitor in percent
	machine.Limits
}

const (
	noAnswer  = -1
	reachable = 0 // there was an answer, but the protocol has no HTTP status
)

// Result is what the platform learns about a check. It never contains
// anything that a service sent, apart from its HTTP status and certificate.
type Result struct {
	SiteID       int64        `json:"site_id"`
	StatusCode   int          `json:"status_code"`
	ResponseTime float64      `json:"response_time"` // milliseconds
	Error        string       `json:"error"`
	Age          float64      `json:"age"` // seconds since the check, set when sending
	Certificate  *Certificate `json:"certificate,omitempty"`

	// At is when the check began. The platform gets the Age instead, because
	// the clock of this machine may be wrong.
	At time.Time `json:"-"`
}

// Certificate is what the platform learns about the one of a website.
type Certificate struct {
	ExpiresAt time.Time `json:"expires_at"`
	Issuer    string    `json:"issuer"`
	Valid     bool      `json:"valid"`
}

// Up tells whether the service is fine.
func (r Result) Up() bool { return r.StatusCode >= 0 && r.StatusCode < 400 }

func (r Result) String() string {
	switch {
	case r.Error != "":
		return "DOWN, " + r.Error
	case r.ResponseTime < 0:
		return "UP"
	case r.StatusCode > 0:
		return fmt.Sprintf("UP, HTTP %d in %.0f ms", r.StatusCode, r.ResponseTime)
	}
	return fmt.Sprintf("UP in %.1f ms", r.ResponseTime)
}

var errUnknownKind = errors.New("this agent doesn't know this kind of monitor, please update it")

// Checker runs checks within the local rules.
type Checker struct {
	rules  rules.Rules
	roots  *x509.CertPool
	health *machine.Sampler
}

// New needs the certificate authorities to trust, nil for those of the system.
func New(rules rules.Rules, roots *x509.CertPool, health *machine.Sampler) *Checker {
	return &Checker{rules: rules, roots: roots, health: health}
}

// Check runs one check. Whatever goes wrong is part of the result.
func (c *Checker) Check(ctx context.Context, job Job) Result {
	timeout := time.Duration(max(job.Timeout, 1)) * time.Second
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	result := Result{SiteID: job.ID, At: time.Now()}
	code, elapsed, err := reachable, time.Duration(0), error(nil)
	target, err := url.Parse(job.URL)
	if err == nil {
		switch strings.ToLower(target.Scheme) {
		case "http", "https":
			code, elapsed, result.Certificate, err = c.checkHTTP(ctx, job, target)
		case "tcp":
			elapsed, err = c.checkTCP(ctx, target.Host)
		case "ping":
			elapsed, err = c.checkPing(ctx, target.Hostname())
		case "machine":
			if err = c.health.Exceeded(job.Options.Limits); err == nil {
				result.ResponseTime = noAnswer // nothing to measure
				return result
			}
		default:
			err = errUnknownKind
		}
	}
	if err != nil {
		result.StatusCode, result.ResponseTime, result.Error = noAnswer, noAnswer, describe(err)
		return result
	}
	result.StatusCode = code
	result.ResponseTime = math.Round(float64(elapsed.Microseconds())/10) / 100
	if code >= 400 {
		result.Error = fmt.Sprintf("HTTP %d", code)
	}
	return result
}
