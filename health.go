package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	sampleEvery  = 10 * time.Second
	sampleWindow = 6 // the processor use is an average over one minute
)

var errNoHealth = errors.New("this container can't see the machine, start it with -v /:/host:ro")

// Health describes the machine in percent.
type Health struct {
	CPU    float64 `json:"cpu"`
	Memory float64 `json:"memory"`
	Disks  []Disk  `json:"disks"`
}

type Disk struct {
	Path string  `json:"path"`
	Used float64 `json:"used"`
}

// Limits of a machine monitor in percent; nil means not watched.
type Limits struct {
	CPU    *float64 `json:"cpu,omitempty"`
	Memory *float64 `json:"memory,omitempty"`
	Disk   *float64 `json:"disk,omitempty"`
}

type limitError []string

func (e limitError) Error() string { return strings.Join(e, ", ") }

func (h Health) exceeded(limits Limits) error {
	var problems limitError
	if limits.CPU != nil && h.CPU >= *limits.CPU {
		problems = append(problems, fmt.Sprintf("CPU is at %.0f%% (limit %g%%)", h.CPU, *limits.CPU))
	}
	if limits.Memory != nil && h.Memory >= *limits.Memory {
		problems = append(problems, fmt.Sprintf("Memory is %.0f%% full (limit %g%%)", h.Memory, *limits.Memory))
	}
	for _, disk := range h.Disks {
		if limits.Disk != nil && disk.Used >= *limits.Disk {
			problems = append(problems, fmt.Sprintf("Disk %s is %.0f%% full (limit %g%%)", disk.Path, disk.Used, *limits.Disk))
		}
	}
	if len(problems) == 0 {
		return nil
	}
	return problems
}

// Sampler watches the machine in the background.
type Sampler struct {
	root string // of the machine's file system, empty if it isn't visible

	mu    sync.Mutex
	ticks []cpuTicks // the latest last
}

type cpuTicks struct{ busy, total uint64 }

func (s *Sampler) run(ctx context.Context) {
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

// read returns the current state of the machine.
func (s *Sampler) read() (Health, error) {
	if s.root == "" {
		return Health{}, errNoHealth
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

func (s *Sampler) exceeded(limits Limits) error {
	health, err := s.read()
	if err != nil {
		return err
	}
	return health.exceeded(limits)
}

func percent(part, whole uint64) float64 {
	if whole == 0 || part > whole {
		return 0
	}
	return float64(part*1000/whole) / 10
}

func readCPU(path string) (cpuTicks, error) {
	var ticks cpuTicks
	data, err := os.ReadFile(path)
	if err != nil {
		return ticks, err
	}
	line, _, _ := strings.Cut(string(data), "\n")
	// cpu user nice system idle iowait irq softirq steal guest guest_nice
	fields := strings.Fields(line)
	if len(fields) < 6 || fields[0] != "cpu" {
		return ticks, fmt.Errorf("%s has an unknown format", path)
	}
	for i, field := range fields[1:min(len(fields), 9)] { // guest time is already part of user
		value, err := strconv.ParseUint(field, 10, 64)
		if err != nil {
			return ticks, err
		}
		ticks.total += value
		if i != 3 && i != 4 {
			ticks.busy += value
		}
	}
	return ticks, nil
}

func readMemory(path string) (float64, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	values := map[string]uint64{}
	lines := bufio.NewScanner(file)
	for lines.Scan() {
		if fields := strings.Fields(lines.Text()); len(fields) >= 2 {
			values[fields[0]], _ = strconv.ParseUint(fields[1], 10, 64)
		}
	}
	total := values["MemTotal:"]
	available, known := values["MemAvailable:"]
	if !known || total == 0 || available > total {
		return 0, fmt.Errorf("%s has an unknown format", path)
	}
	return percent(total-available, total), nil
}

// Real disks. Everything else is in memory, read-only by design or elsewhere.
var diskTypes = []string{"ext2", "ext3", "ext4", "xfs", "btrfs", "zfs", "f2fs", "jfs", "reiserfs", "bcachefs", "vfat", "exfat", "ntfs", "ntfs3", "fuseblk"}

// diskPaths lists where disks are mounted below root, each disk once.
func diskPaths(mounts, root string) []string {
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	byDevice := map[string]string{}
	for _, line := range strings.Split(mounts, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 || !slices.Contains(diskTypes, fields[2]) {
			continue
		}
		path, err := filepath.Rel(root, unescape.Replace(fields[1]))
		if err != nil || path == ".." || strings.HasPrefix(path, "../") {
			continue // belongs to the container, not to the machine
		}
		path = filepath.Join("/", path)
		if known, exists := byDevice[fields[0]]; !exists || len(path) < len(known) {
			byDevice[fields[0]] = path
		}
	}
	paths := make([]string, 0, len(byDevice))
	for _, path := range byDevice {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	return paths
}

// diskUse counts like df: space reserved for root is neither used nor free.
func diskUse(path string) (float64, bool) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil || stat.Blocks == 0 {
		return 0, false
	}
	used := stat.Blocks - stat.Bfree
	return percent(used, used+stat.Bavail), true
}

// machineName and systemName describe where the agent runs.
func machineName(root string) string {
	if root != "" && root != "/" {
		if name, err := os.ReadFile(filepath.Join(root, "etc/hostname")); err == nil && len(strings.TrimSpace(string(name))) > 0 {
			return strings.TrimSpace(string(name))
		}
	}
	name, _ := os.Hostname()
	return name
}

func systemName(root string) string {
	if root == "" {
		return "Container"
	}
	data, _ := os.ReadFile(filepath.Join(root, "etc/os-release"))
	for _, line := range strings.Split(string(data), "\n") {
		if name, found := strings.CutPrefix(line, "PRETTY_NAME="); found {
			return strings.Trim(name, `"'`)
		}
	}
	return "Linux"
}
