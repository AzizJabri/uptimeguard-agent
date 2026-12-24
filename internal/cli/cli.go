// Package cli contains the commands of uptimeguard-agent.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/AzizJabri/uptimeguard-agent/internal/api"
	"github.com/AzizJabri/uptimeguard-agent/internal/config"
	"github.com/AzizJabri/uptimeguard-agent/internal/credentials"
	"github.com/AzizJabri/uptimeguard-agent/internal/version"
)

const usage = `UptimeGuard agent %s

Checks services inside your network and reports to UptimeGuard.

  status                  Show the connection and the machine
  list                    Show the monitors of this agent
  add <address> [flags]   Add a monitor:
                            https://intranet.local/health   website or API
                            tcp://db01:5432                 open port
                            ping://10.0.0.1                 reachable machine
                            machine                         CPU, memory and disks of this machine
  pause <monitor>         Stop checking (use the id or the name)
  resume <monitor>        Check again
  remove <monitor>        Delete a monitor and its history
  test <address>          Check an address once, without saving anything

  enroll                  Connect this machine: --url <address> --token <token>
  run                     Run in the foreground (this is what the service does)
  version                 Show the version

Use "uptimeguard-agent add -h" for its flags. Local rules: %s
`

type command func(context.Context, *config.Config, []string) error

var commands = map[string]command{
	"run":    runCommand,
	"enroll": enrollCommand,
	"status": statusCommand,
	"list":   listCommand,
	"add":    addCommand,
	"pause": func(ctx context.Context, cfg *config.Config, args []string) error {
		return setPaused(ctx, cfg, args, true)
	},
	"resume": func(ctx context.Context, cfg *config.Config, args []string) error {
		return setPaused(ctx, cfg, args, false)
	},
	"remove": removeCommand,
	"test":   testCommand,
}

// Run executes the command in args, without the name of the program.
func Run(args []string) error {
	name := "help"
	if len(args) > 0 {
		name, args = args[0], args[1:]
	}
	switch name {
	case "help", "-h", "--help":
		fmt.Printf(usage, version.Version, config.EnvFile)
		return nil
	case "version", "--version":
		fmt.Println(version.Version)
		return nil
	}

	handler, known := commands[name]
	if !known {
		return fmt.Errorf("unknown command %q, see uptimeguard-agent help", name)
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return handler(ctx, cfg, args)
}

func signIn(ctx context.Context, cfg *config.Config) (*api.Client, error) {
	current, err := credentials.Current(ctx, cfg)
	return &api.Client{URL: current.URL, Key: current.Key}, err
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
