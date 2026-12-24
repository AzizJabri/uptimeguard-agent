package machine

import (
	"fmt"
	"strings"
)

// Health describes the machine in percent.
type Health struct {
	CPU    float64 `json:"cpu"`
	Memory float64 `json:"memory"`
	Disks  []Disk  `json:"disks"`
}

// Disk is a mounted disk and how full it is.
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

// LimitError lists the values that are too high.
type LimitError []string

func (e LimitError) Error() string { return strings.Join(e, ", ") }

// Exceeded returns a LimitError if a value has reached its limit.
func (h Health) Exceeded(limits Limits) error {
	var problems LimitError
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
