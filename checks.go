package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"

	probing "github.com/prometheus-community/pro-bing"
)

// Job is a monitor, as the platform describes it.
type Job struct {
	ID       int64   `json:"id"`
	Name     string  `json:"name"`
	URL      string  `json:"url"`
	Interval int     `json:"check_interval"` // seconds
	Timeout  int     `json:"timeout"`        // seconds
	Method   string  `json:"http_method"`
	Options  Options `json:"options"`
}

type Options struct {
	VerifyTLS *bool `json:"verify_tls,omitempty"`
	// Limits of a machine monitor in percent
	Limits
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

	at time.Time
}

type Certificate struct {
	ExpiresAt time.Time `json:"expires_at"`
	Issuer    string    `json:"issuer"`
	Valid     bool      `json:"valid"`
}

func (r Result) up() bool { return r.StatusCode >= 0 && r.StatusCode < 400 }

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

type Checker struct {
	rules  Rules
	roots  *x509.CertPool
	health *Sampler
}

func (c *Checker) check(ctx context.Context, job Job) Result {
	timeout := time.Duration(max(job.Timeout, 1)) * time.Second
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	result := Result{SiteID: job.ID, at: time.Now()}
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
			if err = c.health.exceeded(job.Options.Limits); err == nil {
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

// ── HTTP ────────────────────────────────────────────────────────────────────

func (c *Checker) checkHTTP(ctx context.Context, job Job, target *url.URL) (int, time.Duration, *Certificate, error) {
	verify := job.Options.VerifyTLS == nil || *job.Options.VerifyTLS
	var certificate *Certificate
	config := &tls.Config{
		// Verified below instead, to learn about certificates that are refused
		InsecureSkipVerify: true,
		VerifyConnection: func(state tls.ConnectionState) error {
			err := c.verifyCertificate(state.PeerCertificates, target.Hostname())
			certificate = describeCertificate(state.PeerCertificates[0], err == nil || !verify)
			if verify {
				return err
			}
			return nil
		},
	}
	if !verify {
		config.MinVersion = tls.VersionTLS10 // old devices, which is why the check is off
	}
	client := http.Client{
		// A redirect is an answer, too: it is reported and not followed
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		// No proxy: internal addresses are contacted directly
		Transport: &http.Transport{DialContext: c.rules.dial, TLSClientConfig: config, DisableKeepAlives: true},
	}
	method := http.MethodGet
	if job.Method == http.MethodHead {
		method = http.MethodHead
	}
	request, err := http.NewRequestWithContext(ctx, method, target.String(), nil)
	if err != nil {
		return 0, 0, nil, err
	}
	request.Header.Set("User-Agent", userAgent())
	started := time.Now()
	response, err := client.Do(request)
	if err != nil {
		return 0, 0, certificate, err
	}
	elapsed := time.Since(started)
	response.Body.Close() // unread
	return response.StatusCode, elapsed, certificate, nil
}

func (c *Checker) verifyCertificate(chain []*x509.Certificate, host string) error {
	intermediates := x509.NewCertPool()
	for _, certificate := range chain[1:] {
		intermediates.AddCert(certificate)
	}
	_, err := chain[0].Verify(x509.VerifyOptions{DNSName: host, Roots: c.roots, Intermediates: intermediates})
	return err
}

func describeCertificate(certificate *x509.Certificate, accepted bool) *Certificate {
	issuer := certificate.Issuer.CommonName
	if len(certificate.Issuer.Organization) > 0 {
		issuer = certificate.Issuer.Organization[0]
	}
	return &Certificate{
		ExpiresAt: certificate.NotAfter.UTC(),
		Issuer:    truncate(issuer, 255),
		Valid:     accepted && time.Now().Before(certificate.NotAfter),
	}
}

// ── TCP and ping ────────────────────────────────────────────────────────────

func (c *Checker) checkTCP(ctx context.Context, address string) (time.Duration, error) {
	started := time.Now()
	conn, err := c.rules.dial(ctx, "tcp", address)
	if err != nil {
		return 0, err
	}
	elapsed := time.Since(started)
	conn.Close()
	return elapsed, nil
}

var errPingNotAllowed = errors.New("the agent isn't allowed to send pings on this machine")

func (c *Checker) checkPing(ctx context.Context, host string) (time.Duration, error) {
	ips, err := c.rules.resolve(ctx, host)
	if err != nil {
		return 0, err
	}
	address := net.IPAddr{IP: ips[0].Unmap().AsSlice()}
	elapsed, err := ping(ctx, address, false)
	if notPermitted(err) {
		// Depends on the system: this way needs CAP_NET_RAW
		if elapsed, err = ping(ctx, address, true); notPermitted(err) {
			return 0, errPingNotAllowed
		}
	}
	return elapsed, err
}

func notPermitted(err error) bool {
	return errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EPROTONOSUPPORT)
}

// ping sends one request per second until the first answer.
func ping(ctx context.Context, address net.IPAddr, raw bool) (time.Duration, error) {
	pinger := probing.New("")
	pinger.SetIPAddr(&address)
	pinger.SetPrivileged(raw)
	pinger.SetLogger(probing.NoopLogger{})
	pinger.OnRecv = func(*probing.Packet) { pinger.Stop() }
	if err := pinger.RunWithContext(ctx); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return 0, err
	}
	if statistics := pinger.Statistics(); statistics.PacketsRecv > 0 {
		return statistics.MinRtt, nil
	}
	return 0, context.DeadlineExceeded
}

// ── Errors ──────────────────────────────────────────────────────────────────

// describe turns an error into a short reason, in the words of the platform.
func describe(err error) string {
	var (
		dns       *net.DNSError
		network   net.Error
		untrusted x509.UnknownAuthorityError
		hostname  x509.HostnameError
		invalid   x509.CertificateInvalidError
		exceeded  limitError
	)
	switch {
	case errors.As(err, &exceeded):
		return truncate(exceeded.Error(), 200)
	case errors.Is(err, errBlocked):
		return "Blocked by the rules on the agent's machine"
	case errors.Is(err, errPingNotAllowed), errors.Is(err, errNoHealth), errors.Is(err, errUnknownKind):
		return capitalize(err.Error())
	case errors.As(err, &untrusted):
		return "The certificate is not trusted"
	case errors.As(err, &hostname):
		return "The certificate belongs to another host name"
	case errors.As(err, &invalid) && invalid.Reason == x509.Expired:
		return "The certificate has expired"
	case errors.As(err, &invalid), strings.Contains(err.Error(), "tls: "), strings.Contains(err.Error(), "to HTTPS client"):
		// Most TLS errors have no type of their own
		return "TLS certificate or handshake error"
	case errors.As(err, &dns) && !dns.IsTimeout:
		return "The host name could not be resolved"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &network) && network.Timeout():
		return "Timed out"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "Connection refused"
	case errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETUNREACH):
		return "The host is not reachable"
	}
	return "Connection failed"
}

func capitalize(text string) string { return strings.ToUpper(text[:1]) + text[1:] }

func truncate(text string, length int) string {
	if characters := []rune(text); len(characters) > length {
		return string(characters[:length-1]) + "…"
	}
	return text
}
