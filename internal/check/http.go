package check

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/AzizJabri/uptimeguard-agent/internal/version"
)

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
	// The transport goes on connecting after ctx has ended, because it hopes to
	// use the connection for something else. So the end has to be told here.
	dial := func(_ context.Context, network, address string) (net.Conn, error) {
		conn, err := c.rules.Dial(ctx, network, address)
		if err == nil {
			// Also ends the TLS handshake with a server that never answers
			deadline, _ := ctx.Deadline()
			err = conn.SetDeadline(deadline)
		}
		return conn, err
	}
	client := http.Client{
		// A redirect is an answer, too: it is reported and not followed
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		// No proxy: internal addresses are contacted directly
		Transport: &http.Transport{DialContext: dial, TLSClientConfig: config, DisableKeepAlives: true},
	}
	method := http.MethodGet
	if job.Method == http.MethodHead {
		method = http.MethodHead
	}
	request, err := http.NewRequestWithContext(ctx, method, target.String(), nil)
	if err != nil {
		return 0, 0, nil, err
	}
	request.Header.Set("User-Agent", version.UserAgent())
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
