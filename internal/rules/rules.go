// Package rules decides what this agent may contact.
package rules

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Rules decide what this agent may contact. They live on the machine only, so
// nobody who controls the platform can use the agent to explore the network
// beyond them.
type Rules struct {
	allow, deny []rule
}

type rule struct {
	network netip.Prefix // or
	name    string       // db01.corp.local or *.corp.local
}

// Cloud machines get passwords and keys from these addresses.
const alwaysDenied = "169.254.0.0/16, fe80::/10, fd00:ec2::254, 100.100.100.200, 168.63.129.16"

var (
	// ErrBlocked means that the rules don't allow an address.
	ErrBlocked  = errors.New("blocked by the rules on the agent's machine")
	namePattern = regexp.MustCompile(`^(\*\.)?[a-z0-9_]([a-z0-9_.-]*[a-z0-9_])?$`)
	numbersOnly = regexp.MustCompile(`^[0-9.]+$`)
)

// Parse reads the settings UPTIMEGUARD_ALLOW and UPTIMEGUARD_DENY.
func Parse(allow, deny string) (Rules, error) {
	var rules Rules
	var err error
	if rules.allow, err = parseList("UPTIMEGUARD_ALLOW", allow); err != nil {
		return rules, err
	}
	rules.deny, err = parseList("UPTIMEGUARD_DENY", alwaysDenied+","+deny)
	return rules, err
}

func parseList(setting, list string) ([]rule, error) {
	var rules []rule
	for _, entry := range strings.FieldsFunc(list, func(r rune) bool { return r == ',' || r == ' ' }) {
		if network, err := netip.ParsePrefix(entry); err == nil {
			rules = append(rules, rule{network: network.Masked()})
		} else if ip, err := netip.ParseAddr(entry); err == nil {
			rules = append(rules, rule{network: netip.PrefixFrom(ip, ip.BitLen())})
		} else if name := normalizeHost(entry); namePattern.MatchString(name) && !numbersOnly.MatchString(name) {
			rules = append(rules, rule{name: name})
		} else {
			return nil, fmt.Errorf("%s: %q is not an address, a network or a host name", setting, entry)
		}
	}
	return rules, nil
}

func normalizeHost(host string) string { return strings.ToLower(strings.TrimSuffix(host, ".")) }

func matches(rules []rule, host string, ip netip.Addr) bool {
	return slices.ContainsFunc(rules, func(r rule) bool {
		if r.network.IsValid() {
			return r.network.Contains(ip)
		}
		if suffix, wildcard := strings.CutPrefix(r.name, "*"); wildcard {
			return strings.HasSuffix(host, suffix)
		}
		return host == r.name
	})
}

func (r Rules) permit(host string, ip netip.Addr) bool {
	host, ip = normalizeHost(host), ip.Unmap().WithZone("")
	// 0.0.0.0 and :: are other ways to reach this machine
	switch ip {
	case netip.IPv4Unspecified():
		ip = netip.AddrFrom4([4]byte{127, 0, 0, 1})
	case netip.IPv6Unspecified():
		ip = netip.IPv6Loopback()
	}
	return !matches(r.deny, host, ip) && (len(r.allow) == 0 || matches(r.allow, host, ip))
}

// Resolve returns the addresses of host that may be contacted. Callers connect
// to exactly these, so a DNS server can't answer differently a second time.
func (r Rules) Resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	var found []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		found = []netip.Addr{ip}
	} else if found, err = net.DefaultResolver.LookupNetIP(ctx, "ip", host); err != nil {
		return nil, err
	}
	permitted := slices.DeleteFunc(found, func(ip netip.Addr) bool { return !r.permit(host, ip) })
	if len(permitted) == 0 {
		return nil, ErrBlocked
	}
	slices.SortStableFunc(permitted, func(a, b netip.Addr) int {
		return a.Unmap().BitLen() - b.Unmap().BitLen() // IPv4 first
	})
	return permitted, nil
}

// Dial connects to host:port, if the rules allow it.
func (r Rules) Dial(ctx context.Context, _, address string) (net.Conn, error) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return nil, fmt.Errorf("invalid port %q", portText)
	}
	ips, err := r.Resolve(ctx, host)
	if err != nil {
		return nil, err
	}
	var dialer net.Dialer
	for i, ip := range ips {
		attempt, cancel := ctx, context.CancelFunc(func() {})
		if deadline, ok := ctx.Deadline(); ok {
			// Leave time for the remaining addresses
			attempt, cancel = context.WithTimeout(ctx, time.Until(deadline)/time.Duration(len(ips)-i))
		}
		var conn net.Conn
		conn, err = dialer.DialContext(attempt, "tcp", netip.AddrPortFrom(ip, uint16(port)).String())
		cancel()
		if err == nil {
			return conn, nil
		}
	}
	return nil, err
}
