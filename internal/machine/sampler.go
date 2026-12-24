// Package machine reads the state of the machine the agent runs on.
package machine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	sampleEvery  = 10 * time.Second
	sampleWindow = 6 // the processor use is an average over one minute
)

// ErrNotVisible means that the agent runs in a container without the mount.
var ErrNotVisible = errors.New("this container can't see the machine, start it with -v /:/host:ro")

// Sampler watches the machine in the background.
type Sampler struct {
	root string // of the machine's file system, empty if it isn't visible

	mu    sync.Mutex
	ticks []cpuTicks // the latest last
}

// NewSampler takes the root of the machine's file system, empty if it isn't visible.
func NewSampler(root string) *Sampler { return &Sampler{root: root} }

// Run measures the use of the processor until ctx ends.
func (s *Sampler) Run(ctx context.Context) {
	ticker := time.NewTicker(sampleEvery)
	defer ticker.Stop()
	for {
		s.sample()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Sampler) sample() {
	ticks, err := readCPU("/proc/stat")
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ticks = append(s.ticks, ticks)
	if len(s.ticks) > sampleWindow+1 {
		s.ticks = s.ticks[1:]
	}
}

// Read returns the current state of the machine.
func (s *Sampler) Read() (Health, error) {
	if s.root == "" {
		return Health{}, ErrNotVisible
	}
	s.mu.Lock()
	enough := len(s.ticks) > 1
	s.mu.Unlock()
	if !enough { // just started
		s.sample()
		time.Sleep(time.Second)
		s.sample()
	}
	memory, err := readMemory("/proc/meminfo")
	if err != nil {
		return Health{}, err
	}
	mounts, err := os.ReadFile("/proc/self/mounts")
	if err != nil {
		return Health{}, err
	}
	health := Health{Memory: memory, Disks: []Disk{}}
	for _, path := range diskPaths(string(mounts), s.root) {
		if used, ok := diskUse(filepath.Join(s.root, path)); ok {
			health.Disks = append(health.Disks, Disk{Path: path, Used: used})
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.ticks) > 1 {
		first, last := s.ticks[0], s.ticks[len(s.ticks)-1]
		health.CPU = percent(last.busy-first.busy, last.total-first.total)
	}
	return health, nil
}

// Exceeded returns a LimitError if a value is too high right now.
func (s *Sampler) Exceeded(limits Limits) error {
	health, err := s.Read()
	if err != nil {
		return err
	}
	return health.Exceeded(limits)
}
