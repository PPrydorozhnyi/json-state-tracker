#!/data/data/com.termux/files/usr/bin/bash
set -euo pipefail
umask 077
root="$HOME/.state-tracker"
services="$PREFIX/var/service"
service="$services/state-tracker"
if [[ -d bin/android-armv7 ]]; then
    (cd bin/android-armv7 && sha256sum -c poller.sha256)
    mv bin/android-armv7/poller poller
    chmod 700 poller
else
    test "$(go env GOOS)/$(go env GOARCH)" = android/arm
    go build -p 2 -trimpath -o poller .
fi
# Prove the new executable can start on this phone before switching releases.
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
cat > "$service/run.new" <<'SH'
#!/data/data/com.termux/files/usr/bin/sh
umask 077
exec python "$HOME/.state-tracker/current/deploy/termux/manage.py" daemon
SH
chmod 700 "$service/run.new"
mv "$service/run.new" "$service/run"
python deploy/termux/manage.py publish
