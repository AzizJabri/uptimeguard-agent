#!/bin/bash
# Installs, updates, reconnects and removes the agent on a machine with systemd.
# Changes the machine, so run it only in CI or in a container:
#
#   sudo bash test/installer.sh <directory with uptimeguard-agent-linux-*>
set -euo pipefail

downloads=$(realpath "$1")
here=$(realpath "$(dirname "$0")")
installer="$here/../install.sh"
work=$(mktemp -d)
log=$work/results.log
export UPTIMEGUARD_DOWNLOAD=http://127.0.0.1:8900/download UPTIMEGUARD_ALLOW_HTTP=1

cp "$downloads"/uptimeguard-agent-linux-* "$work"
(cd "$work" && sha256sum uptimeguard-agent-linux-* > checksums.txt)
touch "$log"
python3 "$here/platform.py" "$work" "$log" &
trap 'kill %1; rm -rf "$work"' EXIT
sleep 1

ok() { echo "ok: $*"; }
fail() { echo "FAILED: $*"; journalctl -u uptimeguard-agent --no-pager | tail -30; exit 1; }
refused() { if sh "$installer" "$@" > "$work/out" 2>&1; then fail "should have been refused: $*"; fi; }
wait_for() { for _ in $(seq 40); do if grep -q "$1" "$log"; then return; fi; sleep 0.5; done; cat "$log"; fail "no $1"; }

refused
grep -q 'token is missing' "$work/out" || fail "wrong message"
refused --url http://127.0.0.1:8900/api --token enr_wrong
[ ! -e /var/lib/uptimeguard-agent/agent.json ] || fail "a refused token left a key"
ok "nothing works without a valid token"

echo 'UPTIMEGUARD_ALLOW_HTTP=1' >> /etc/uptimeguard-agent/agent.env
sh "$installer" --url http://127.0.0.1:8900/api --token enr_first
[ "$(stat -c '%U %a' /var/lib/uptimeguard-agent/agent.json)" = "uptimeguard-agent 600" ] || fail "the key is not protected"
[ "$(ps -o user:20= -C uptimeguard-agent)" = uptimeguard-agent ] || fail "runs as the wrong user"
wait_for '"site_id": 1, "status_code": 0'
wait_for '"site_id": 2, "status_code": 0'
wait_for '"site_id": 3, "status_code": 0'
wait_for '"health": {"cpu"'
ok "installed, and ping, port and machine checks work inside the locked-down service"

refused --url http://127.0.0.1:8900/api --token enr_first
systemctl is-active --quiet uptimeguard-agent || fail "a refused token stopped the agent"
ok "a used token is refused and the agent goes on"

sh "$installer"
systemctl is-active --quiet uptimeguard-agent || fail "not running after the update"
grep -q '^UPTIMEGUARD_ALLOW_HTTP=1' /etc/uptimeguard-agent/agent.env || fail "the update changed the local rules"
ok "updated without a token"

sed -i 's/^./0/; s/^\(.\)./\10/' "$work/checksums.txt"
before=$(sha256sum /usr/local/bin/uptimeguard-agent)
refused
grep -q damaged "$work/out" || fail "wrong message"
[ "$(sha256sum /usr/local/bin/uptimeguard-agent)" = "$before" ] || fail "a damaged download was installed"
(cd "$work" && sha256sum uptimeguard-agent-linux-* > checksums.txt)
ok "a damaged download is refused"

: > "$log"
uptimeguard-agent enroll --url http://127.0.0.1:8900/api --token enr_second
systemctl restart uptimeguard-agent
wait_for '"key": "upm_second"'
ok "connected again with a new token"

systemctl is-enabled --quiet uptimeguard-agent || fail "doesn't start with the machine"
systemd-analyze security uptimeguard-agent --no-pager | tail -1

sh "$installer" --uninstall
for path in /usr/local/bin/uptimeguard-agent /etc/uptimeguard-agent /var/lib/uptimeguard-agent /etc/systemd/system/uptimeguard-agent.service; do
  [ ! -e "$path" ] || fail "$path is still there"
done
if id uptimeguard-agent 2> /dev/null; then fail "the user is still there"; fi
ok "removed without a trace"
