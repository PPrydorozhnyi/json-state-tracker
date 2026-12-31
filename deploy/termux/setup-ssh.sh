#!/data/data/com.termux/files/usr/bin/bash
# Called on the phone during installation. This script configures future boots;
# the smaller script inside the heredoc is what Termux:Boot actually executes.
# The two runit services are independent: pausing polling must not lock us out.
set -euo pipefail
umask 077
service="$PREFIX/var/service/sshd"
boot="$HOME/.termux/boot"
# Verify the packaged service and sshd configuration before replacing the hook.
# This checks syntax, not network reachability after the next Android reboot.
test -x "$service/run"
sshd -t
mkdir -p "$boot"
# Stage outside the directory scanned by Termux:Boot, then rename the completed
# executable into place. A partial write must not become another startup job.
temp=$(mktemp "$HOME/.termux/boot-script.XXXXXXXX")
trap 'rm -f "$temp"' EXIT
cat > "$temp" <<'SH'
#!/data/data/com.termux/files/usr/bin/sh
# Android boot lacks the login shell's profile. Supply the Termux paths before
# requesting a wake lock and launching runsvdir for all enabled services.
export PREFIX=/data/data/com.termux/files/usr
export PATH="$PREFIX/bin:$PATH"
termux-wake-lock
. "$PREFIX/etc/profile.d/start-services.sh"
SH
chmod 700 "$temp"
mv "$temp" "$boot/60-state-tracker"
# Apply the same environment setup to the current session without rebooting.
termux-wake-lock
. "$PREFIX/etc/profile.d/start-services.sh"
# runsv reads the down marker when starting. Do not compete with a manually
# started listener on port 8022 or interrupt the SSH connection installing this.
rm -f "$service/down"
echo "SSH enabled under runit for subsequent boots."
