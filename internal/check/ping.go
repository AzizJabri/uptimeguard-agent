package check

import (
	"context"
	"errors"
	"net"
	"os"
	"syscall"
	"time"

	probing "github.com/prometheus-community/pro-bing"
)

var errPingNotAllowed = errors.New("the agent isn't allowed to send pings on this machine")

func (c *Checker) checkPing(ctx context.Context, host string) (time.Duration, error) {
	ips, err := c.rules.Resolve(ctx, host)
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
