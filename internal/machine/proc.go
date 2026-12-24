package machine

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
)

type cpuTicks struct{ busy, total uint64 }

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

func percent(part, whole uint64) float64 {
	if whole == 0 || part > whole {
		return 0
	}
	return float64(part*1000/whole) / 10
}
