package cli

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"text/tabwriter"

	"github.com/AzizJabri/uptimeguard-agent/internal/config"
	"github.com/AzizJabri/uptimeguard-agent/internal/machine"
	"github.com/AzizJabri/uptimeguard-agent/internal/version"
)

func statusCommand(ctx context.Context, cfg *config.Config, args []string) error {
	if _, err := parse(newFlags("status"), args); err != nil {
		return err
	}
	client, err := signIn(ctx, cfg)
	if err != nil {
		return err
	}
	overview, err := client.Overview(ctx)
	if err != nil {
		return err
	}
	table := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	row := func(label, value string) { fmt.Fprintf(table, "%s\t%s\n", label, value) }
	row("Agent", fmt.Sprintf("%s (team %s)", overview.Name, overview.Team))
	row("Server", client.URL)
	row("Monitors", strconv.Itoa(overview.Monitors))
	own := version.Version
	if overview.LatestVersion != "" && overview.LatestVersion != version.Version {
		own += fmt.Sprintf(" (the latest is %s)", overview.LatestVersion)
	}
	row("Version", own)
	if !overview.LocalManagement {
		row("Changes", "only on the platform")
	}
	if health, err := machine.NewSampler(cfg.HostRoot).Read(); err == nil {
		row("CPU", fmt.Sprintf("%.0f%%", health.CPU))
		row("Memory", fmt.Sprintf("%.0f%%", health.Memory))
		for _, disk := range health.Disks {
			row("Disk "+disk.Path, fmt.Sprintf("%.0f%%", disk.Used))
		}
	}
	return table.Flush()
}
