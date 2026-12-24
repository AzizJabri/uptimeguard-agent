// Command uptimeguard-agent checks services inside a private network and
// reports the results to UptimeGuard.
//
// It opens every connection itself and listens on no port. The platform can
// tell it what to check, but never to run a program or change its own rules.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

// Set by the release build.
var version = "dev"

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

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	command := "help"
	if len(args) > 0 {
		command, args = args[0], args[1:]
	}
	switch command {
	case "help", "-h", "--help":
		fmt.Printf(usage, version, envFile)
		return nil
	case "version", "--version":
		fmt.Println(version)
		return nil
	}

	handler, known := commands[command]
	if !known {
		return fmt.Errorf("unknown command %q, see uptimeguard-agent help", command)
	}
	config, err := loadConfig()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return handler(ctx, config, args)
}
