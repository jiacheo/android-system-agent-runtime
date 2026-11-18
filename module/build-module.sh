#!/bin/bash
# Build the System Agent Runtime as a root module (Magisk / KernelSU / APatch) for rooted Android 14+ arm64 phones:
#   module/build-module.sh                   -> out/sar-module-<version>.zip
#   (SAR_MODULE_SARD=<binary> SAR_MODULE_VERSION=<label>: package another sard build, for update tests)
#
# The same sard, sar-exec and system UI source as the system image. The differences are packaging only:
#  - the UI app is a privileged app (/system/priv-app) instead of the system UID: the manifest's sharedUserId is
#    dropped and the APK is signed with the module key (SAR_MODULE_KEY name under ~/.cache/sar/keys,
#    created once; keep it: an update must be signed with the same key). sard trusts the app by its package entry.
#  - SELinux rules as magiskpolicy statements (template/sepolicy.rule) instead of CIL;
#  - sard is started by the module's service.sh in its own domain instead of by init.
# The base image (sar-base.img, ~2 GB) is not in the zip; it is pushed to the phone separately.
set -euo pipefail
SYS=$(cd "$(dirname "$0")/.." && pwd)
OUT=$SYS/out
KEY=${SAR_MODULE_KEY:-sar-module}
VER=${SAR_MODULE_VERSION:-$(grep "^var Version = " "$SYS/sard/main.go" | cut -d"\"" -f2)}
CODE=$(echo "$VER" | awk -F. '{printf "%d%02d%02d", $1, $2, $3}')

"$SYS/tools/build-native.sh" >/dev/null

T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
# the UI app as a privileged app: same source, no system UID
sed '/android:sharedUserId="android.uid.system"/d' "$SYS/app/AndroidManifest.xml" > "$T/AndroidManifest.xml"
grep -q sharedUserId "$T/AndroidManifest.xml" && { echo "sharedUserId still present" >&2; exit 1; }
# A privileged app whose privileged permission is missing from the allowlist stops Android from booting. Every
# permission the app asks for must be known here as not privileged, or be granted in the allowlist file.
NOT_PRIVILEGED="POST_NOTIFICATIONS ACCESS_NETWORK_STATE HIDE_OVERLAY_WINDOWS QUERY_ALL_PACKAGES"
ALLOW="$SYS/module/template/system/etc/permissions/privapp-permissions-org.sar.system.xml"
for p in $(grep -o 'uses-permission android:name="android.permission.[A-Z_]*"' "$T/AndroidManifest.xml" | sed 's/.*permission\.//; s/"//'); do
  case " $NOT_PRIVILEGED " in *" $p "*) continue ;; esac
  grep -q "name=\"android.permission.$p\"" "$ALLOW" || { echo "permission $p: add it to $ALLOW or to NOT_PRIVILEGED" >&2; exit 1; }
done
"$SYS/tools/build-apk.sh" --manifest "$T/AndroidManifest.xml" --res "$SYS/app/res" --src "$SYS/app/src" \
  --out "$T/SarSystem.apk" --test-key "$KEY" >/dev/null

M=$T/module
cp -R "$SYS/module/template" "$M"
mkdir -p "$M/system/bin" "$M/system/priv-app/SarSystem"
cp "${SAR_MODULE_SARD:-$OUT/sard}" "$M/system/bin/sard"   # SAR_MODULE_SARD: another sard build (update tests)
cp "$OUT/sar-exec" "$M/system/bin/"
cp "$T/SarSystem.apk" "$M/system/priv-app/SarSystem/SarSystem.apk"
cat > "$M/module.prop" <<EOF
id=sar
name=System Agent Runtime
version=$VER
versionCode=$CODE
author=System Agent Runtime
description=Runs apps' AI Agents in private, system-hosted Linux workspaces with their own browser, after one consent prompt. Needs the base image in /data/sar. No warranty: use at your own risk.
EOF
ZIP=$OUT/sar-module-$VER.zip
rm -f "$ZIP"
(cd "$M" && zip -qr -X "$ZIP" .)
echo "$ZIP"
