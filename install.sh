#!/bin/sh
# Installs, updates or removes the UptimeGuard agent on Linux with systemd.
#
#   Install:    sh install.sh --url <server> --token <setup token>
#   Update:     sh install.sh
#   Uninstall:  sh install.sh --uninstall
#
# Needs root. Sets up:
#   /usr/local/bin/uptimeguard-agent                the program
#   /etc/systemd/system/uptimeguard-agent.service   the service
#   /etc/uptimeguard-agent/agent.env                local rules, never changed by us
#   /var/lib/uptimeguard-agent                      the key of this agent
#   a system user "uptimeguard-agent" without any rights
set -eu

NAME=uptimeguard-agent
PROGRAM=/usr/local/bin/$NAME
UNIT=/etc/systemd/system/$NAME.service
CONFIG=/etc/$NAME
STATE=/var/lib/$NAME
# UPTIMEGUARD_VERSION=1.2.3 installs a certain version
if [ -n "${UPTIMEGUARD_VERSION:-}" ]; then release="download/v${UPTIMEGUARD_VERSION#v}"; else release=latest/download; fi
DOWNLOAD=${UPTIMEGUARD_DOWNLOAD:-https://github.com/AzizJabri/uptimeguard-agent/releases/$release}

say() { printf '%s\n' "$*"; }
fail() { printf 'Error: %s\n' "$*" >&2; exit 1; }
has() { command -v "$1" > /dev/null 2>&1; }

fetch() { # <file> <target>
  if has curl; then curl -fsSL --retry 3 -o "$2" "$DOWNLOAD/$1"
  elif has wget; then wget -q -O "$2" "$DOWNLOAD/$1"
  else fail "curl or wget is needed."
  fi || fail "$DOWNLOAD/$1 could not be downloaded."
}

uninstall() {
  systemctl disable --now $NAME 2> /dev/null || true
  rm -f "$UNIT" "$PROGRAM"
  systemctl daemon-reload
  rm -rf "$CONFIG" "$STATE"
  if id $NAME > /dev/null 2>&1; then userdel $NAME; fi
  say "The agent was removed. Delete it on the Agents page as well, if you no longer need it."
}

write_unit() {
  cat > "$UNIT" << UNIT_END
[Unit]
Description=UptimeGuard agent
Documentation=https://github.com/AzizJabri/uptimeguard-agent
Wants=network-online.target
After=network-online.target

[Service]
ExecStart=$PROGRAM run
User=$NAME
Restart=always
RestartSec=10
StateDirectory=$NAME
StateDirectoryMode=0700
UMask=0077

# The agent only needs the network, its own key, and permission to send pings
AmbientCapabilities=CAP_NET_RAW
CapabilityBoundingSet=CAP_NET_RAW
NoNewPrivileges=yes
ProtectSystem=strict
# Not "yes", which would hide how full a separate /home is
ProtectHome=read-only
PrivateTmp=yes
PrivateDevices=yes
ProtectClock=yes
ProtectHostname=yes
ProtectControlGroups=yes
ProtectKernelLogs=yes
ProtectKernelModules=yes
ProtectKernelTunables=yes
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
RestrictNamespaces=yes
RestrictRealtime=yes
RestrictSUIDSGID=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
SystemCallArchitectures=native
SystemCallFilter=@system-service

[Install]
WantedBy=multi-user.target
UNIT_END
  chmod 644 "$UNIT"
}

write_config() {
  mkdir -p "$CONFIG"
  if [ ! -f "$CONFIG/agent.env" ]; then
    cat > "$CONFIG/agent.env" << 'ENV_END'
# Local rules of the UptimeGuard agent. The platform can't change them.
# After a change: systemctl restart uptimeguard-agent
#
# Contact only these networks, addresses and names (default: everything)
#UPTIMEGUARD_ALLOW=10.0.0.0/8, 192.168.1.10, *.corp.local
#
# Never contact these. Cloud metadata addresses are always denied.
#UPTIMEGUARD_DENY=10.0.99.0/24
#
# Trust the certificates of your own certificate authority
#UPTIMEGUARD_CA_FILE=/etc/uptimeguard-agent/ca.pem
#
# Reach the platform through a proxy. Checks never use it.
#HTTPS_PROXY=http://proxy.corp.local:3128
ENV_END
  fi
  chmod 755 "$CONFIG"
  chmod 644 "$CONFIG/agent.env"
}

main() {
  url='' token='' remove=no
  while [ $# -gt 0 ]; do
    case $1 in
      --url) [ $# -gt 1 ] || fail "--url needs a value."; url=$2; shift 2 ;;
      --token) [ $# -gt 1 ] || fail "--token needs a value."; token=$2; shift 2 ;;
      --uninstall) remove=yes; shift ;;
      *) fail "Unknown option $1. Please copy the full command from the Agents page." ;;
    esac
  done

  [ "$(uname -s)" = Linux ] || fail "This installer is for Linux. On other systems, use the Docker image."
  [ "$(id -u)" = 0 ] || fail "Please run this as root, for example with sudo."
  [ -d /run/systemd/system ] || fail "This machine doesn't use systemd. Please use the Docker image."
  if [ $remove = yes ]; then uninstall; return; fi

  if [ -n "$token" ] && [ -z "$url" ]; then fail "--url is missing. Please copy the full command from the Agents page."; fi
  if [ -z "$token" ] && [ ! -f "$STATE/agent.json" ]; then
    fail "--token is missing. Create an agent on the Agents page and copy the command shown there."
  fi
  case $(uname -m) in
    x86_64 | amd64) arch=amd64 ;;
    aarch64 | arm64) arch=arm64 ;;
    armv7* | armv6*) arch=arm ;;
    *) fail "There is no agent for $(uname -m) processors." ;;
  esac
  has sha256sum || fail "sha256sum is needed."

  work=$(mktemp -d)
  trap 'rm -rf "$work"' EXIT
  file=$NAME-linux-$arch
  say "Downloading the agent ..."
  fetch checksums.txt "$work/checksums.txt"
  fetch "$file" "$work/$file"
  wanted=$(awk -v file="$file" '$2 == file { print $1 }' "$work/checksums.txt")
  [ -n "$wanted" ] || fail "There is no checksum for $file."
  [ "$(sha256sum < "$work/$file" | cut -d ' ' -f 1)" = "$wanted" ] || fail "The download is damaged. Nothing was changed."

  if ! id $NAME > /dev/null 2>&1; then
    shell=/usr/sbin/nologin; [ -x $shell ] || shell=/sbin/nologin; [ -x $shell ] || shell=/bin/false
    useradd --system --user-group --no-create-home --home-dir "$STATE" --shell "$shell" $NAME
  fi
  install -m 755 "$work/$file" "$PROGRAM.new"
  mv -f "$PROGRAM.new" "$PROGRAM" # works while the old version runs
  if has restorecon; then restorecon "$PROGRAM" || true; fi
  install -d -m 700 -o $NAME -g $NAME "$STATE"
  write_config
  write_unit

  if [ -n "$token" ]; then "$PROGRAM" enroll --url "$url" --token "$token"; fi

  systemctl daemon-reload
  systemctl enable --quiet $NAME
  systemctl restart $NAME
  sleep 2
  systemctl is-active --quiet $NAME || fail "The service doesn't start. See: journalctl -u $NAME"
  say "The agent $("$PROGRAM" version) is running and starts with the machine."
  say "Add monitors on the platform or here: sudo $NAME help"
}

# At the end, so that nothing runs if the download of this script was cut off
main "$@"
