package check

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"strings"
	"syscall"

	"github.com/AzizJabri/uptimeguard-agent/internal/machine"
	"github.com/AzizJabri/uptimeguard-agent/internal/rules"
)

// describe turns an error into a short reason, in the words of the platform.
func describe(err error) string {
	var (
		dns       *net.DNSError
		network   net.Error
		untrusted x509.UnknownAuthorityError
		hostname  x509.HostnameError
		invalid   x509.CertificateInvalidError
		exceeded  machine.LimitError
	)
	switch {
	case errors.As(err, &exceeded):
		return truncate(exceeded.Error(), 200)
	case errors.Is(err, rules.ErrBlocked):
		return "Blocked by the rules on the agent's machine"
	case errors.Is(err, errPingNotAllowed), errors.Is(err, machine.ErrNotVisible), errors.Is(err, errUnknownKind):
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
