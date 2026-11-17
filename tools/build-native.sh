#!/bin/bash
# Build the native runtime binaries into out: sard (Go, static linux/arm64) and sar-exec (C, NDK, static).
set -euo pipefail
SYS=$(cd "$(dirname "$0")/.." && pwd)
OUT=$SYS/out
mkdir -p "$OUT"
SDK=${ANDROID_HOME:-${ANDROID_SDK_ROOT:-$HOME/Library/Android/sdk}}
NDK=${ANDROID_NDK_HOME:-$(ls -d "$SDK"/ndk/* | sort -V | tail -1)}
CC=$(ls "$NDK"/toolchains/llvm/prebuilt/*/bin/aarch64-linux-android34-clang | head -1)
( cd "$SYS/sard" && GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$OUT/sard" . )
"$CC" -O2 -Wall -Wextra -Wno-unused-result -static -s -o "$OUT/sar-exec" "$SYS/native/sar-exec.c"
echo "$OUT/sard $OUT/sar-exec"
