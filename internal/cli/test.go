package cli

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/AzizJabri/uptimeguard-agent/internal/check"
	"github.com/AzizJabri/uptimeguard-agent/internal/config"
	"github.com/AzizJabri/uptimeguard-agent/internal/machine"
)

func testCommand(ctx context.Context, cfg *config.Config, args []string) error {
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
	checker := check.New(cfg.Rules, cfg.Roots, machine.NewSampler(cfg.HostRoot))
	result := checker.Check(ctx, check.Job{
		URL: address, Timeout: int(timeout.Seconds()),
		Options: check.Options{VerifyTLS: &verify, Limits: machine.Limits{CPU: &limit, Memory: &limit, Disk: &limit}},
	})
	if certificate := result.Certificate; certificate != nil {
		fmt.Printf("Certificate from %s, valid until %s\n", printable(certificate.Issuer), certificate.ExpiresAt.Format(time.DateOnly))
	}
	if !result.Up() {
		return errors.New(result.String())
	}
	fmt.Println(result)
	return nil
}
