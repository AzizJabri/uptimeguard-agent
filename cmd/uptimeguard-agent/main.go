// Command uptimeguard-agent checks services inside a private network and
// reports the results to UptimeGuard.
//
// It opens every connection itself and listens on no port. The platform can
// tell it what to check, but never to run a program or change its own rules.
package main

import (
	"fmt"
	"os"

	"github.com/AzizJabri/uptimeguard-agent/internal/cli"
)

func main() {
	if err := cli.Run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}
