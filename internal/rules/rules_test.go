package rules

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"
)

func mustRules(t *testing.T, allow, deny string) Rules {
	t.Helper()
	rules, err := Parse(allow, deny)
	if err != nil {
		t.Fatal(err)
	}
	return rules
}

func TestPermit(t *testing.T) {
	for _, test := range []struct {
		allow, deny, host, ip string
		want                  bool
	}{
		{"", "", "db01", "10.0.0.5", true},
		{"", "", "metadata", "169.254.169.254", false},
		{"", "", "metadata", "::ffff:169.254.169.254", false}, // the same address, written as IPv6
		{"169.254.0.0/16", "", "metadata", "169.254.169.254", false},
		{"", "", "x", "fe80::1%eth0", false},
		{"", "10.0.0.0/8", "db01", "10.0.0.5", false},
		{"", "*.secret.local", "a.secret.local", "10.0.0.5", false},
		{"", "*.secret.local", "A.Secret.Local.", "10.0.0.5", false},
		{"10.0.0.0/8", "", "db01", "10.0.0.5", true},
		{"10.0.0.0/8", "", "db01", "192.168.0.5", false},
		{"10.0.0.0/8", "10.0.0.5", "db01", "10.0.0.5", false},
		{"*.corp.local", "", "db.corp.local", "10.0.0.5", true},
		{"*.corp.local", "", "corp.local", "10.0.0.5", false},
		{"*.corp.local", "", "evilcorp.local", "10.0.0.5", false},
		{"db01, 192.168.0.1", "", "db01", "10.0.0.5", true},
		{"db01, 192.168.0.1", "", "router", "192.168.0.1", true},
		{"db01, 192.168.0.1", "", "db02", "10.0.0.6", false},
		{"db01", "", "db01", "169.254.169.254", false}, // a name can't open a denied address
		{"", "127.0.0.0/8", "x", "0.0.0.0", false},     // reaches this machine, too
		{"", "::1", "x", "::", false},
		{"", "", "x", "0.0.0.0", true},
	} {
		if got := mustRules(t, test.allow, test.deny).permit(test.host, netip.MustParseAddr(test.ip)); got != test.want {
			t.Errorf("allow %q, deny %q: %s (%s) = %v, want %v", test.allow, test.deny, test.host, test.ip, got, test.want)
		}
	}
}

func TestInvalidRulesStopTheAgent(t *testing.T) {
	for _, list := range []string{"10.0.0.0/33", "10.0.0.300", "10.0.0", "http://db01", "db01:5432", "a*b", "*", "*.", "-", "a/b"} {
		if _, err := Parse(list, ""); err == nil {
			t.Errorf("%q was accepted", list)
		}
		if _, err := Parse("", list); err == nil {
			t.Errorf("%q was accepted", list)
		}
	}
}

func TestDialChecksTheResolvedAddress(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := mustRules(t, "localhost", "").Dial(ctx, "tcp", "localhost:"+port)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	for _, rules := range []Rules{mustRules(t, "", "127.0.0.0/8, ::1"), mustRules(t, "10.0.0.0/8", "")} {
		for _, host := range []string{"localhost", "127.0.0.1"} {
			if _, err := rules.Dial(ctx, "tcp", net.JoinHostPort(host, port)); !errors.Is(err, ErrBlocked) {
				t.Errorf("%s: %v", host, err)
			}
		}
	}
}
