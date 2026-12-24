// Package retry holds the waiting times while the platform can't be reached.
package retry

import (
	"context"
	"time"
)

const (
	First = 5 * time.Second
	Last  = time.Minute
)

// Next doubles the waiting time, up to Last.
func Next(wait time.Duration) time.Duration { return min(wait*2, Last) }

// Sleep waits and returns false if ctx ended first.
func Sleep(ctx context.Context, wait time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(wait):
		return true
	}
}
