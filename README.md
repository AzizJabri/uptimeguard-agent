# UptimeGuard agent

Checks services inside your network and reports the results to [UptimeGuard](https://uptimeguard.tn): internal websites,
databases, machines that should answer a ping, and the processor, memory and disks of the machine it runs on.

The agent opens every connection itself. You don't have to open a port, and nothing can connect to it.

## Install

Create an agent on the **Agents** page of UptimeGuard. It shows a command with a setup token that works once and expires
after an hour.

**Linux with systemd** (x64, ARM):

```sh
curl -fsSL https://github.com/AzizJabri/uptimeguard-agent/releases/latest/download/install.sh | sudo sh -s -- --url <server> --token <token>
```

Run the installer again without options to update, or with `--uninstall` to remove everything.

**Docker**:

```sh
docker run -d --name uptimeguard-agent --restart unless-stopped --network host --hostname "$(hostname)" \
  -e UPTIMEGUARD_URL=<server> -e UPTIMEGUARD_TOKEN=<token> \
  -v uptimeguard-agent:/var/lib/uptimeguard-agent -v /:/host:ro \
  ghcr.io/azizjabri/uptimeguard-agent
```

- Keep the volume `uptimeguard-agent`, it holds the key.
- `-v /:/host:ro` is only for watching the disks of the machine. Leave it out if you don't need that.
- `--network host` lets the agent reach services on the machine itself. Without it, `localhost` is the container.

## Use

Monitors can be managed on the platform or on the machine:

```sh
sudo uptimeguard-agent add https://intranet.local/health --name Intranet
sudo uptimeguard-agent add tcp://db01:5432 --every 5m
sudo uptimeguard-agent add ping://10.0.0.1
sudo uptimeguard-agent add machine --disk 85
sudo uptimeguard-agent list
sudo uptimeguard-agent pause Intranet
uptimeguard-agent test https://10.0.0.5 --insecure     # checks once, saves nothing
```

An admin of the team can switch off changes from the machine on the Agents page.

## What it can and can't do

- It runs the checks above, every 30 seconds it asks for its list of monitors, and it sends results and the state of the machine.
- It never sends what a service answered, except the HTTP status, the time it took, and the issuer and expiry date of the
  certificate.
- It can't run commands or scripts, and it doesn't update itself. The platform has no way to ask for either.
- It runs as its own user without rights, apart from sending pings.
- While the platform can't be reached, checks go on and up to 10,000 results are sent later.

### Local rules

Rules in `/etc/uptimeguard-agent/agent.env` limit what the agent contacts. The platform can neither see nor change them, so
they hold even if somebody gets access to your account.

| Setting | Meaning |
| --- | --- |
| `UPTIMEGUARD_ALLOW` | Contact only these, for example `10.0.0.0/8, 192.168.1.10, *.corp.local`. Default: everything. |
| `UPTIMEGUARD_DENY` | Never contact these. Wins over `UPTIMEGUARD_ALLOW`. |
| `UPTIMEGUARD_CA_FILE` | Certificates of your own certificate authority, in PEM format. |
| `HTTPS_PROXY` | Proxy to reach the platform. Checks never use it. |

Networks and addresses are compared with the address that a name resolves to. The addresses where cloud machines get their
passwords (such as `169.254.169.254`) are always denied. Restart the service after a change:
`sudo systemctl restart uptimeguard-agent`. In Docker, set the same names with `-e`.

## When a check fails

The agent checks again after 30 seconds instead of waiting for the next interval, until the monitor has failed as often as
you allow (`--failures`). You hear about an outage sooner, and a single failed check still doesn't alert. Monitors of the
machine itself keep their interval, so that a short peak isn't counted several times.

## Verify a download

The installer compares the SHA-256 checksum. Every file is built by GitHub Actions from this repository, which you can check:

```sh
gh attestation verify uptimeguard-agent-linux-amd64 --repo AzizJabri/uptimeguard-agent
```

## Development

```sh
go test ./...                                          # needs no network
CGO_ENABLED=0 go build -o dist/uptimeguard-agent-linux-amd64 ./cmd/uptimeguard-agent
sudo bash test/installer.sh dist                       # changes the machine, use a container or CI
```

| Folder | What it does |
| --- | --- |
| `cmd/uptimeguard-agent` | Starts the program |
| `internal/cli` | The commands |
| `internal/runner` | Checks on time, reports, keeps results while the platform is away |
| `internal/check` | One file for each kind of check, and the reasons of failures in plain words |
| `internal/machine` | Processor, memory and disks |
| `internal/rules` | The local rules, enforced on every connection |
| `internal/api` | Everything that is sent to or asked from the platform |
| `internal/credentials` | Setup token and key |
| `internal/config` | Local settings |
| `test` | The installer on a real system |

Use `UPTIMEGUARD_ALLOW_HTTP=1` to connect to a development server without https. A tag such as `v1.2.3` publishes a release.

## Contributing

Every pull request that improves the agent is welcome: fixes, new kinds of checks, more systems, better texts. For a bigger
change, open an issue first, so that nobody does the work twice.

- Add a test for what you change. Every pull request runs the tests and installs the agent on x64 and ARM.
- Two things stay as they are, because people rely on them: the agent opens every connection itself, and the platform can't
  make it run commands.

## License

[MIT](LICENSE)
