package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/AzizJabri/uptimeguard-agent/internal/api"
	"github.com/AzizJabri/uptimeguard-agent/internal/config"
	"github.com/AzizJabri/uptimeguard-agent/internal/machine"
)

func listCommand(ctx context.Context, cfg *config.Config, args []string) error {
	if _, err := parse(newFlags("list"), args); err != nil {
		return err
	}
	client, err := signIn(ctx, cfg)
	if err != nil {
		return err
	}
	monitors, err := client.Monitors(ctx)
	if err != nil {
		return err
	}
	if len(monitors) == 0 {
		fmt.Println("No monitors yet. Add one with: uptimeguard-agent add <address>")
		return nil
	}
	table := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "ID\tSTATE\tNAME\tADDRESS\tEVERY\tUPTIME")
	for _, m := range monitors {
		fmt.Fprintf(table, "%d\t%s\t%s\t%s\t%s\t%.2f%%\n",
			m.ID, m.State(), printable(m.Name), printable(m.URL), formatInterval(m.Interval), m.Uptime)
	}
	return table.Flush()
}

func addCommand(ctx context.Context, cfg *config.Config, args []string) error {
	flags := newFlags("add")
	name := flags.String("name", "", "`name` shown in the dashboard (default: the address)")
	every := flags.Duration("every", 0, "time between two checks, such as 5m (default: as often as the plan allows)")
	timeout := flags.Duration("timeout", 0, "how long to wait for an answer (default 10s)")
	failures := flags.Int("failures", 0, "alert after this many failures in a row (default 3)")
	head := flags.Bool("head", false, "send HEAD instead of GET")
	insecure := flags.Bool("insecure", false, "accept any certificate, for example a self-signed one")
	limits := map[string]*float64{
		"cpu":    flags.Float64("cpu", 90, "machine: alert at this processor use in `percent`, 0 for never"),
		"memory": flags.Float64("memory", 90, "machine: alert at this memory use in `percent`, 0 for never"),
		"disk":   flags.Float64("disk", 90, "machine: alert at this disk use in `percent`, 0 for never"),
	}
	values, err := parse(flags, args, "<address>")
	if err != nil {
		return err
	}
	address := values[0]
	data, options := map[string]any{}, map[string]any{}
	if address == "machine" || strings.HasPrefix(address, "machine:") {
		address, data["name"] = "machine://local", machine.Name(cfg.HostRoot)
		for limit, value := range limits {
			if *value > 0 {
				options[limit] = *value
			} else {
				options[limit] = nil
			}
		}
	} else {
		parsed, err := url.Parse(address)
		if err != nil || parsed.Host == "" {
			return errors.New("please enter a full address, such as https://intranet.local, tcp://db01:5432 or ping://10.0.0.1")
		}
		data["name"] = parsed.Host
		if *insecure {
			options["verify_tls"] = false
		}
		if *head {
			data["http_method"] = "HEAD"
		}
	}
	data["url"], data["options"] = address, options
	if *name != "" {
		data["name"] = *name
	}
	if *every > 0 {
		data["check_interval"] = int(every.Seconds())
	}
	if *timeout > 0 {
		data["timeout"] = int(timeout.Seconds())
	}
	if *failures > 0 {
		data["retries"] = *failures
	}

	client, err := signIn(ctx, cfg)
	if err != nil {
		return err
	}
	created, err := client.AddMonitor(ctx, data)
	if err != nil {
		return err
	}
	fmt.Printf("Added %q with the id %d. It is checked every %s, starting within 30 seconds.\n",
		printable(created.Name), created.ID, formatInterval(created.Interval))
	return nil
}

// findMonitor looks for an id or a name.
func findMonitor(ctx context.Context, cfg *config.Config, wanted string) (*api.Client, api.Monitor, error) {
	client, err := signIn(ctx, cfg)
	if err != nil {
		return nil, api.Monitor{}, err
	}
	monitors, err := client.Monitors(ctx)
	if err != nil {
		return nil, api.Monitor{}, err
	}
	var found []api.Monitor
	for _, m := range monitors {
		if strconv.FormatInt(m.ID, 10) == wanted {
			return client, m, nil
		}
		if strings.EqualFold(m.Name, wanted) {
			found = append(found, m)
		}
	}
	switch len(found) {
	case 0:
		return nil, api.Monitor{}, fmt.Errorf("this agent has no monitor %q, see uptimeguard-agent list", wanted)
	case 1:
		return client, found[0], nil
	}
	return nil, api.Monitor{}, fmt.Errorf("several monitors are called %q, please use the id", wanted)
}

func setPaused(ctx context.Context, cfg *config.Config, args []string, paused bool) error {
	name, done := "resume", "is checked again"
	if paused {
		name, done = "pause", "is paused"
	}
	values, err := parse(newFlags(name), args, "<monitor>")
	if err != nil {
		return err
	}
	client, m, err := findMonitor(ctx, cfg, values[0])
	if err != nil {
		return err
	}
	if err := client.SetPaused(ctx, m.ID, paused); err != nil {
		return err
	}
	fmt.Printf("%q %s.\n", printable(m.Name), done)
	return nil
}

func removeCommand(ctx context.Context, cfg *config.Config, args []string) error {
	flags := newFlags("remove")
	yes := flags.Bool("yes", false, "don't ask")
	values, err := parse(flags, args, "<monitor>")
	if err != nil {
		return err
	}
	client, m, err := findMonitor(ctx, cfg, values[0])
	if err != nil {
		return err
	}
	if !*yes {
		fmt.Printf("Delete %q (%s) with its history and incidents? [y/N] ", printable(m.Name), printable(m.URL))
		answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if answer = strings.ToLower(strings.TrimSpace(answer)); answer != "y" && answer != "yes" {
			return errors.New("nothing was deleted")
		}
	}
	if err := client.DeleteMonitor(ctx, m.ID); err != nil {
		return err
	}
	fmt.Printf("%q was deleted.\n", printable(m.Name))
	return nil
}
