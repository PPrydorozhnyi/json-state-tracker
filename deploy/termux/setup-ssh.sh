#!/data/data/com.termux/files/usr/bin/bash
set -euo pipefail
umask 077
service="$PREFIX/var/service/sshd"
boot="$HOME/.termux/boot"
test -x "$service/run"
sshd -t
mkdir -p "$boot"
temp=$(mktemp "$HOME/.termux/boot-script.XXXXXXXX")
trap 'rm -f "$temp"' EXIT
cat > "$temp" <<'SH'
#!/data/data/com.termux/files/usr/bin/sh
export PREFIX=/data/data/com.termux/files/usr
export PATH="$PREFIX/bin:$PATH"
termux-wake-lock
. "$PREFIX/etc/profile.d/start-services.sh"
SH
chmod 700 "$temp"
mv "$temp" "$boot/60-state-tracker"
termux-wake-lock
. "$PREFIX/etc/profile.d/start-services.sh"
# runsv reads the down marker when starting. Do not compete with a manually
# started listener on port 8022 or interrupt the SSH connection installing this.
rm -f "$service/down"
echo "SSH enabled under runit for subsequent boots."
