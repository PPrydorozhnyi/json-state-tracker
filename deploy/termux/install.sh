#!/data/data/com.termux/files/usr/bin/bash
# Phone-only entry point, invoked from a fresh, unpublished release directory.
# $PWD contains replaceable code. $root survives upgrades and holds secrets,
# history and snapshots. $services is owned by Termux's runit supervisor.
set -euo pipefail
umask 077
root="$HOME/.state-tracker"
services="$PREFIX/var/service"
service="$services/state-tracker"
if [[ -d bin/android-armv7 ]]; then
    # Verify the bytes received on the phone before restoring execute permission.
    # Both branches must leave an executable named ./poller in this release.
    (cd bin/android-armv7 && sha256sum -c poller.sha256)
    mv bin/android-armv7/poller poller
    chmod 700 poller
else
    # Limit concurrent compiler processes on the low-memory phone. The Go
    # toolchain is optional and should never be queried in the binary branch.
    test "$(go env GOOS)/$(go env GOARCH)" = android/arm
    go build -p 2 -trimpath -o poller .
fi
# Prove the new executable can start on this phone before switching releases.
# A disabled target exercises config parsing and the Android dynamic linker
# without fetching a site. Override credentials and heartbeat explicitly so
# neither inherited settings nor the production targets can cause a real send.
printf '%s\n' '[{"name":"smoke","enabled":false,"format":"json","endpoint":"https://fixture.invalid","item_path":"items","fields":[{"name":"label","path":"label"}]}]' > smoke.json
TARGETS_FILE="$PWD/smoke.json" MASK_SECRETS=false HEALTHCHECKS_URL='' TARGET_SECRETS='{}' \
    TELEGRAM_BOT_TOKEN=fixture TELEGRAM_CHAT_ID=fixture ./poller
rm smoke.json
bash deploy/termux/setup-ssh.sh
mkdir -p "$services" "$root/state"
if [[ ! -d $service ]]; then
    # runsvdir must never see an enabled service before initial state import.
    mkdir "$PWD/new-service"
    touch "$PWD/new-service/down"
    mv -T "$PWD/new-service" "$service"
fi
# Quote the heredoc delimiter so HOME expands at service startup, not install
# time. runit executes this file from its own directory; resolve current at
# each restart. exec replaces the shell so signals reach the supervisor directly.
cat > "$service/run.new" <<'SH'
#!/data/data/com.termux/files/usr/bin/sh
umask 077
exec python "$HOME/.state-tracker/current/deploy/termux/manage.py" daemon
SH
chmod 700 "$service/run.new"
mv "$service/run.new" "$service/run"
# Publish from this candidate, never through current (which still points to the
# previous code). The manager validates configuration and switches the symlink
# under lock. A failed publish does not roll back service or boot file changes.
python deploy/termux/manage.py publish
