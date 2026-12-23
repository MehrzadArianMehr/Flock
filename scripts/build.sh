#!/bin/bash
# Builds flock-render into dist/ for every supported computer:
#   macos/flock-render               Intel and Apple Silicon
#   windows-amd64/flock-render.exe
#   windows-arm64/flock-render.exe
# Run it on a Mac: joining the two Mac architectures needs lipo.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

build() { CGO_ENABLED=0 GOOS="$1" GOARCH="$2" go build -trimpath -ldflags "-s -w" -o "$3" .; }

mkdir -p dist/macos
for arch in amd64 arm64; do build darwin "$arch" "dist/macos-$arch/flock-render"; done
lipo -create dist/macos-amd64/flock-render dist/macos-arm64/flock-render -output dist/macos/flock-render
codesign --force --sign - dist/macos/flock-render
for arch in amd64 arm64; do build windows "$arch" "dist/windows-$arch/flock-render.exe"; done

echo "dist/macos/flock-render ($(lipo -archs dist/macos/flock-render))"
ls dist/windows-*/flock-render.exe
