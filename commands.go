package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
)

var commands = map[string]func(context.Context, *Config, []string) error{
	"run":    runCommand,
	"enroll": enrollCommand,
	"status": statusCommand,
	"list":   listCommand,
	"add":    addCommand,
	"pause":  func(ctx context.Context, c *Config, args []string) error { return setPaused(ctx, c, args, true) },
	"resume": func(ctx context.Context, c *Config, args []string) error { return setPaused(ctx, c, args, false) },
	"remove": removeCommand,
	"test":   testCommand,
}

// parse reads flags before and after the other arguments.
func parse(flags *flag.FlagSet, args []string, wanted ...string) ([]string, error) {
	flags.Usage = func() {
		fmt.Fprintf(flags.Output(), "Usage: uptimeguard-agent %s\n", strings.Join(append([]string{flags.Name()}, wanted...), " "))
		flags.PrintDefaults()
	}
	var values []string
	for {
		if err := flags.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				os.Exit(0)
			}
			os.Exit(2) // the reason was printed already
		}
		if flags.NArg() == 0 {
			break
		}
		values, args = append(values, flags.Arg(0)), flags.Args()[1:]
	}
	if len(values) != len(wanted) {
		return nil, fmt.Errorf("usage: uptimeguard-agent %s", strings.Join(append([]string{flags.Name()}, wanted...), " "))
	}
	return values, nil
}

func newFlags(name string) *flag.FlagSet { return flag.NewFlagSet(name, flag.ContinueOnError) }

// ── Connection ──────────────────────────────────────────────────────────────

const setupTokenPrefix = "enr_"

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// connect uses up a setup token and stores the key.
func (c *Config) connect(ctx context.Context, address, token string) (Credentials, string, error) {
	address, err := checkServerURL(address)
	if err != nil {
		return Credentials{}, "", err
	}
	if err := c.checkStateDir(); err != nil {
		return Credentials{}, "", err
	}
	enrolled, err := enroll(ctx, address, token, describeMachine(c))
	if err != nil {
		return Credentials{}, "", err
	}
	credentials := Credentials{URL: address, Key: enrolled.Key, TokenHash: hashToken(token)}
	return credentials, enrolled.Agent.Name, c.saveCredentials(credentials)
}

// credentials finds out how to sign in. In a container, UPTIMEGUARD_TOKEN is
// either a setup token, used at the first start, or a key.
func (c *Config) credentials(ctx context.Context) (Credentials, error) {
	address, token := os.Getenv("UPTIMEGUARD_URL"), os.Getenv("UPTIMEGUARD_TOKEN")
	if token != "" && !strings.HasPrefix(token, setupTokenPrefix) {
		address, err := checkServerURL(address)
		return Credentials{URL: address, Key: token}, err
	}
	stored, err := c.loadCredentials()
	if token == "" || (err == nil && stored.TokenHash == hashToken(token)) {
		return stored, err
	}
	connected, name, connectErr := c.connect(ctx, address, token)
	if connectErr == nil {
		log.Printf("Connected as %s", name)
		return connected, nil
	}
	if err == nil {
		log.Printf("The new token was not accepted (%v), using the stored key", connectErr)
		return stored, nil
	}
	return connected, connectErr
}

func enrollCommand(ctx context.Context, config *Config, args []string) error {
	flags := newFlags("enroll")
	address := flags.String("url", os.Getenv("UPTIMEGUARD_URL"), "`address` of the server")
	token := flags.String("token", os.Getenv("UPTIMEGUARD_TOKEN"), "setup `token` from the Agents page")
	if _, err := parse(flags, args); err != nil {
		return err
	}
	if *address == "" || *token == "" {
		return errors.New("please copy the full command from the Agents page, it contains --url and --token")
	}
	_, name, err := config.connect(ctx, *address, *token)
	if err != nil {
		return err
	}
	fmt.Printf("Connected as %q.\n", name)
	return nil
}

func runCommand(ctx context.Context, config *Config, args []string) error {
	if _, err := parse(newFlags("run"), args); err != nil {
		return err
	}
	if os.Getenv("JOURNAL_STREAM") != "" {
		log.SetFlags(0) // the journal adds the time itself
	}
	credentials, err := config.credentials(ctx)
	for retry := firstRetry; err != nil; retry = min(retry*2, lastRetry) {
		// The platform may be away for a moment during the first start
		if ctx.Err() != nil {
			return nil
		}
		var status *StatusError
		if errors.Is(err, errNotConnected) || !strings.Contains(err.Error(), "can't be reached") && !(errors.As(err, &status) && status.Code >= 500) {
			return err
		}
		log.Printf("%v, trying again", err)
		sleep(ctx, retry)
		credentials, err = config.credentials(ctx)
	}
	newRunner(config, credentials).run(ctx)
	return nil
}

// ── Management ──────────────────────────────────────────────────────────────

func (c *Config) server(ctx context.Context) (*Server, error) {
	credentials, err := c.credentials(ctx)
	return &Server{url: credentials.URL, key: credentials.Key}, err
}

func statusCommand(ctx context.Context, config *Config, args []string) error {
	if _, err := parse(newFlags("status"), args); err != nil {
		return err
	}
	server, err := config.server(ctx)
	if err != nil {
		return err
	}
	var overview Overview
	if err := server.call(ctx, http.MethodGet, "/agent-runner/status/", nil, &overview); err != nil {
		return err
	}
	table := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	row := func(label, value string) { fmt.Fprintf(table, "%s\t%s\n", label, value) }
	row("Agent", fmt.Sprintf("%s (team %s)", overview.Name, overview.Team))
	row("Server", server.url)
	row("Monitors", strconv.Itoa(overview.Monitors))
	own := version
	if overview.LatestVersion != "" && overview.LatestVersion != version {
		own += fmt.Sprintf(" (the latest is %s)", overview.LatestVersion)
	}
	row("Version", own)
	if !overview.LocalManagement {
		row("Changes", "only on the platform")
	}
	if health, err := (&Sampler{root: config.hostRoot}).read(); err == nil {
		row("CPU", fmt.Sprintf("%.0f%%", health.CPU))
		row("Memory", fmt.Sprintf("%.0f%%", health.Memory))
		for _, disk := range health.Disks {
			row("Disk "+disk.Path, fmt.Sprintf("%.0f%%", disk.Used))
		}
	}
	return table.Flush()
}

func listCommand(ctx context.Context, config *Config, args []string) error {
	if _, err := parse(newFlags("list"), args); err != nil {
		return err
	}
	_, monitors, err := loadMonitors(ctx, config)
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
			m.ID, m.state(), printable(m.Name), printable(m.URL), formatInterval(m.Interval), m.Uptime)
	}
	return table.Flush()
}

func loadMonitors(ctx context.Context, config *Config) (*Server, []Monitor, error) {
	server, err := config.server(ctx)
	if err != nil {
		return nil, nil, err
	}
	var monitors []Monitor
	return server, monitors, server.call(ctx, http.MethodGet, "/agent-runner/monitors/", nil, &monitors)
}

// printable keeps names written by others from controlling the terminal.
func printable(text string) string {
	return strings.Map(func(r rune) rune {
		if !strconv.IsPrint(r) {
			return -1
		}
		return r
	}, text)
}

func formatInterval(seconds int) string {
	if seconds%60 != 0 {
		return fmt.Sprintf("%ds", seconds)
	}
	return fmt.Sprintf("%dm", seconds/60)
}

func addCommand(ctx context.Context, config *Config, args []string) error {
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
		address, data["name"] = "machine://local", machineName(config.hostRoot)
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

	server, err := config.server(ctx)
	if err != nil {
		return err
	}
	var created Monitor
	if err := server.call(ctx, http.MethodPost, "/agent-runner/monitors/", data, &created); err != nil {
		return err
	}
	fmt.Printf("Added %q with the id %d. It is checked every %s, starting within 30 seconds.\n",
		printable(created.Name), created.ID, formatInterval(created.Interval))
	return nil
}

// findMonitor looks for an id or a name.
func findMonitor(ctx context.Context, config *Config, wanted string) (*Server, Monitor, error) {
	server, monitors, err := loadMonitors(ctx, config)
	if err != nil {
		return nil, Monitor{}, err
	}
	var found []Monitor
	for _, m := range monitors {
		if strconv.FormatInt(m.ID, 10) == wanted {
			return server, m, nil
		}
		if strings.EqualFold(m.Name, wanted) {
			found = append(found, m)
		}
	}
	switch len(found) {
	case 0:
		return nil, Monitor{}, fmt.Errorf("this agent has no monitor %q, see uptimeguard-agent list", wanted)
	case 1:
		return server, found[0], nil
	}
	return nil, Monitor{}, fmt.Errorf("several monitors are called %q, please use the id", wanted)
}

func monitorPath(m Monitor) string { return fmt.Sprintf("/agent-runner/monitors/%d/", m.ID) }

func setPaused(ctx context.Context, config *Config, args []string, paused bool) error {
	name, done := "resume", "is checked again"
	if paused {
		name, done = "pause", "is paused"
	}
	values, err := parse(newFlags(name), args, "<monitor>")
	if err != nil {
		return err
	}
	server, m, err := findMonitor(ctx, config, values[0])
	if err != nil {
		return err
	}
	if err := server.call(ctx, http.MethodPatch, monitorPath(m), map[string]bool{"disabled": paused}, nil); err != nil {
		return err
	}
	fmt.Printf("%q %s.\n", printable(m.Name), done)
	return nil
}

func removeCommand(ctx context.Context, config *Config, args []string) error {
	flags := newFlags("remove")
	yes := flags.Bool("yes", false, "don't ask")
	values, err := parse(flags, args, "<monitor>")
	if err != nil {
		return err
	}
	server, m, err := findMonitor(ctx, config, values[0])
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
	if err := server.call(ctx, http.MethodDelete, monitorPath(m), nil, nil); err != nil {
		return err
	}
	fmt.Printf("%q was deleted.\n", printable(m.Name))
	return nil
}

func testCommand(ctx context.Context, config *Config, args []string) error {
	flags := newFlags("test")
	timeout := flags.Duration("timeout", 10*time.Second, "how long to wait for an answer")
	insecure := flags.Bool("insecure", false, "accept any certificate")
	values, err := parse(flags, args, "<address>")
	if err != nil {
		return err
	}
	address, verify, limit := values[0], !*insecure, 90.0
	if address == "machine" {
		address = "machine://local"
	}
	checker := Checker{rules: config.rules, roots: config.roots, health: &Sampler{root: config.hostRoot}}
	result := checker.check(ctx, Job{
		URL: address, Timeout: int(timeout.Seconds()),
		Options: Options{VerifyTLS: &verify, Limits: Limits{CPU: &limit, Memory: &limit, Disk: &limit}},
	})
	if certificate := result.Certificate; certificate != nil {
		fmt.Printf("Certificate from %s, valid until %s\n", printable(certificate.Issuer), certificate.ExpiresAt.Format(time.DateOnly))
	}
	if !result.up() {
		return errors.New(result.String())
	}
	fmt.Println(result)
	return nil
}
