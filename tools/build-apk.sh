#!/bin/bash
# Build a small framework-only APK without Gradle (aapt2 + javac + d8 + apksigner from the Android SDK).
#
#   build-apk.sh --manifest M.xml [--res DIR] --src DIR [--src DIR...] --out OUT.apk
#                (--platform-key | --key KEY.pk8 --cert CERT.pem | --debug-key) [--package NAME] [--label TEXT]
#
#   --platform-key  sign with the AOSP test platform key (what the emulator system image trusts); the key is
#                   downloaded from AOSP into a cache outside the repository and is never committed.
#   --package/--label rewrite the manifest package and label (used to build several probe apps from one source).
set -euo pipefail
SDK=${ANDROID_HOME:-${ANDROID_SDK_ROOT:-$HOME/Library/Android/sdk}}
BT=$(ls -d "$SDK"/build-tools/* | sort -V | tail -1)
JAR=$SDK/platforms/android-34/android.jar
CACHE=${SAR_KEY_CACHE:-$HOME/.cache/sar/keys}
MANIFEST="" RES="" OUT="" KEY="" CERT="" PKG="" LABEL="" SIGN="" TESTKEY=""
SRCS=()
while [ $# -gt 0 ]; do
  case $1 in
    --manifest) MANIFEST=$2; shift 2;;
    --res) RES=$2; shift 2;;
    --src) SRCS+=("$2"); shift 2;;
    --out) OUT=$2; shift 2;;
    --key) KEY=$2; shift 2;;
    --cert) CERT=$2; shift 2;;
    --package) PKG=$2; shift 2;;
    --label) LABEL=$2; shift 2;;
    --platform-key) SIGN=platform; shift;;
    --debug-key) SIGN=debug; shift;;
    --test-key) SIGN=test; TESTKEY=$2; shift 2;;
    *) echo "unknown argument $1" >&2; exit 2;;
  esac
done
[ -n "$MANIFEST" ] && [ -n "$OUT" ] && [ ${#SRCS[@]} -gt 0 ] || { echo "missing --manifest/--src/--out" >&2; exit 2; }
[ -f "$JAR" ] || { echo "need platforms/android-34 in $SDK" >&2; exit 1; }

mkdir -p "$CACHE"
if [ "$SIGN" = platform ]; then
  for f in platform.pk8 platform.x509.pem; do
    if [ ! -s "$CACHE/$f" ]; then
      curl -fsSL "https://android.googlesource.com/platform/build/+/refs/heads/main/target/product/security/$f?format=TEXT" | base64 -d > "$CACHE/$f.tmp"
      mv "$CACHE/$f.tmp" "$CACHE/$f"
    fi
  done
  KEY=$CACHE/platform.pk8 CERT=$CACHE/platform.x509.pem
elif [ "$SIGN" = debug ] || [ "$SIGN" = test ]; then
  NAME=debug; [ "$SIGN" = test ] && NAME=test-$TESTKEY
  if [ ! -s "$CACHE/$NAME.pk8" ]; then
    openssl req -x509 -newkey rsa:2048 -nodes -days 10000 -subj "/CN=SAR $NAME" -keyout "$CACHE/$NAME.key" -out "$CACHE/$NAME.x509.pem" 2>/dev/null
    openssl pkcs8 -topk8 -inform PEM -outform DER -nocrypt -in "$CACHE/$NAME.key" -out "$CACHE/$NAME.pk8"
  fi
  KEY=$CACHE/$NAME.pk8 CERT=$CACHE/$NAME.x509.pem
fi
[ -n "$KEY" ] && [ -n "$CERT" ] || { echo "choose a signing key" >&2; exit 2; }

T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
cp "$MANIFEST" "$T/AndroidManifest.xml"
if [ -n "$PKG" ]; then
  python3 - "$T/AndroidManifest.xml" "$PKG" "$LABEL" <<'PY'
import re, sys
p, pkg, label = sys.argv[1], sys.argv[2], sys.argv[3]
s = open(p).read()
s = re.sub(r'package="[^"]+"', 'package="%s"' % pkg, s, count=1)
if label:
    s = re.sub(r'(<application[^>]*?android:label=")[^"]*"', r'\g<1>%s"' % label, s, count=1, flags=re.S)
open(p, 'w').write(s)
PY
fi
mkdir -p "$T/compiled" "$T/gen" "$T/classes" "$T/dex"
LINK_RES=()
if [ -n "$RES" ]; then
  "$BT/aapt2" compile --dir "$RES" -o "$T/compiled/res.zip"
  LINK_RES=("$T/compiled/res.zip")
fi
"$BT/aapt2" link -o "$T/base.apk" -I "$JAR" --manifest "$T/AndroidManifest.xml" --java "$T/gen" \
  --min-sdk-version 34 --target-sdk-version 34 ${LINK_RES[@]+"${LINK_RES[@]}"}
find "${SRCS[@]}" "$T/gen" -name '*.java' > "$T/sources.txt"
if ! javac -nowarn -encoding UTF-8 --release 11 -classpath "$JAR" -d "$T/classes" @"$T/sources.txt" > "$T/javac.log" 2>&1; then
  grep -v "^Note:" "$T/javac.log" >&2; echo "javac failed" >&2; exit 1
fi
"$BT/d8" --min-api 34 --lib "$JAR" --output "$T/dex" $(find "$T/classes" -name '*.class')
cp "$T/base.apk" "$T/unsigned.apk"
( cd "$T/dex" && zip -q -j "$T/unsigned.apk" classes.dex )
"$BT/zipalign" -f -p 4 "$T/unsigned.apk" "$T/aligned.apk"
"$BT/apksigner" sign --key "$KEY" --cert "$CERT" --out "$OUT" "$T/aligned.apk"
echo "$OUT"
