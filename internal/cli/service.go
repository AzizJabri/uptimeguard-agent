package cli

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"

	"github.com/AzizJabri/uptimeguard-agent/internal/config"
	"github.com/AzizJabri/uptimeguard-agent/internal/credentials"
	"github.com/AzizJabri/uptimeguard-agent/internal/runner"
)

// The commands that the installer and the service use.

func enrollCommand(ctx context.Context, cfg *config.Config, args []string) error {
	flags := newFlags("enroll")
	address := flags.String("url", os.Getenv("UPTIMEGUARD_URL"), "`address` of the server")
	token := flags.String("token", os.Getenv("UPTIMEGUARD_TOKEN"), "setup `token` from the Agents page")
	if _, err := parse(flags, args); err != nil {
		return err
	}
	if *address == "" || *token == "" {
		return errors.New("please copy the full command from the Agents page, it contains --url and --token")
	}
	_, name, err := credentials.Connect(ctx, cfg, *address, *token)
	if err != nil {
		return err
	}
	fmt.Printf("Connected as %q.\n", name)
	return nil
}

func runCommand(ctx context.Context, cfg *config.Config, args []string) error {
	if _, err := parse(newFlags("run"), args); err != nil {
		return err
	}
	if os.Getenv("JOURNAL_STREAM") != "" {
		log.SetFlags(0) // the journal adds the time itself
	}
	current, err := credentials.Wait(ctx, cfg)
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		return err
	}
	runner.New(cfg, current).Run(ctx)
	return nil
}
