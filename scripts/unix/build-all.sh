#!/usr/bin/env bash
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
PROJECT_DIR="$(dirname "$(dirname "$SCRIPT_DIR")")"
cd "$PROJECT_DIR"
VERSION="${VERSION:-dev}"
mkdir -p bin
for target_os in windows linux darwin; do
    for target_arch in amd64 arm64; do
        output="bin/tavi-${target_os}-${target_arch}"
        if [ "$target_os" = windows ]; then output="${output}.exe"; fi
        CGO_ENABLED=0 GOOS="$target_os" GOARCH="$target_arch" go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o "$output" .
        echo "完成: $output"
    done
done
