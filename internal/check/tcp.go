package check

import (
	"context"
	"time"
)

func (c *Checker) checkTCP(ctx context.Context, address string) (time.Duration, error) {
	started := time.Now()
	conn, err := c.rules.Dial(ctx, "tcp", address)
	if err != nil {
		return 0, err
	}
	elapsed := time.Since(started)
	conn.Close()
	return elapsed, nil
}
