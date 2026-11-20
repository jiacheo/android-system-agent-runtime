#!/bin/bash
# Runs inside the Debian chroot on the build emulator (as root). Installs the base packages and prepares the
# fixed layout every Agent environment sees. Called by build-base.sh.
set -euo pipefail
umask 022 # the build shell may run with umask 0: nothing in the base is left writable by everyone
export DEBIAN_FRONTEND=noninteractive
export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
cat > /etc/apt/sources.list.d/debian.sources <<'SRC'
Types: deb
URIs: http://deb.debian.org/debian
Suites: trixie trixie-updates
Components: main
Signed-By: /usr/share/keyrings/debian-archive-keyring.gpg

Types: deb
URIs: http://deb.debian.org/debian-security
Suites: trixie-security
Components: main
Signed-By: /usr/share/keyrings/debian-archive-keyring.gpg
SRC
rm -f /etc/apt/sources.list
# Android's network stack: apt's _apt sandbox user is not in AID_INET, so it cannot open sockets.
echo 'APT::Sandbox::User "root";' > /etc/apt/apt.conf.d/99sar-build
apt-get update -o Acquire::Retries=3
PKGS=$(grep -vE '^\s*(#|$)' /root/packages.txt | tr '\n' ' ')
for try in 1 2 3 4 5; do
  apt-get install -y --no-install-recommends -o Acquire::Retries=5 $PKGS && break
  [ $try = 5 ] && exit 1; echo "apt retry $try"; sleep 5
done
# Debian ships the setuid sandbox helper separately in some releases
apt-get install -y --no-install-recommends chromium-sandbox 2>/dev/null || echo "chromium-sandbox: not a separate package here"
# locales
sed -i 's/^# *\(en_US.UTF-8\)/\1/; s/^# *\(zh_CN.UTF-8\)/\1/' /etc/locale.gen
locale-gen >/dev/null
# Node 22 (from the official arm64 tarball, unpacked to /opt/node by build-base.sh)
for b in node npm npx corepack; do ln -sf /opt/node/bin/$b /usr/local/bin/$b; done
node -v
# No set-user-ID or set-group-ID programs in the base (su, mount, passwd, chfn, ...): nothing in an environment
# needs them, and each is a way from an environment user to root. The runtime mounts the base nosuid as well; this
# keeps the image itself clean.
find / -xdev -type f -perm /6000 -exec chmod ug-s {} + 2>/dev/null || true
# The one exception, the browser's sandbox helper: root-owned 4755 (FR-GUI-03: ordinary protections stay on). The
# runtime lets set-user-ID take effect for this file only.
SB=$(ls /usr/lib/chromium/chrome-sandbox 2>/dev/null || true)
[ -n "$SB" ] && chown root:root "$SB" && chmod 4755 "$SB"
chromium --version
# Fixed layout. /home/agent is the Agent's persistent volume (mounted per environment); /run/sar holds the
# contract socket; /sar is read-only runtime glue.
id agent >/dev/null 2>&1 || useradd -M -d /home/agent -s /bin/bash agent
mkdir -p /home/agent /run/sar /sar/bin
ln -sf /usr/share/zoneinfo/UTC /etc/localtime
# environment-wide policy for the browser: no password manager, downloads stay in ~/Downloads
mkdir -p /etc/chromium/policies/managed
cat > /etc/chromium/policies/managed/sar.json <<'POL'
{
  "PasswordManagerEnabled": false,
  "AutofillCreditCardEnabled": false,
  "AutofillAddressEnabled": false,
  "DownloadDirectory": "/home/agent/Downloads",
  "PromptForDownloadLocation": false,
  "BrowserSignin": 0,
  "SyncDisabled": true,
  "MetricsReportingEnabled": false,
  "DefaultBrowserSettingEnabled": false,
  "SafeBrowsingProtectionLevel": 1
}
POL
# trim
apt-get clean
rm -rf /var/lib/apt/lists/* /var/cache/apt/*.bin /usr/share/doc/* /usr/share/man/* /usr/share/info/* /root/packages.txt /root/inside.sh /etc/apt/apt.conf.d/99sar-build
rm -f /etc/resolv.conf /etc/hosts; : > /etc/resolv.conf
printf '127.0.0.1 localhost\n::1 localhost\n' > /etc/hosts
echo "sar-base debian=$(cat /etc/debian_version) node=$(node -v) $(chromium --version 2>/dev/null | head -1) built=$(date -u +%FT%TZ)" > /etc/sar-base-release
cat /etc/sar-base-release
