#!/bin/bash
# Builds dist/Flock.app for Intel and Apple Silicon Macs, with flock-render inside.
#   scripts/build-app.sh            universal release build
#   scripts/build-app.sh --native   this Mac's architecture only, faster
#   scripts/build-app.sh --debug    the same with debugging, into dist/debug
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
name=Flock kind=release to=dist
case "${1:-}" in
  "") archs=(x86_64 arm64) ;;
  --native) archs=("$(uname -m)") ;;
  --debug) archs=("$(uname -m)") kind=debug to=dist/debug ;;
  *) echo "usage: $0 [--native | --debug]" >&2; exit 2 ;;
esac
work="$(mktemp -d)"
trap '/bin/rm -rf "$work"' EXIT
apps=() tools=()
for arch in "${archs[@]}"; do
  # Each architecture has its own build folder: SwiftPM shares one build
  # database between triples in the same folder.
  build=(swift build --package-path mac -c "$kind" --product "$name" --scratch-path "mac/.build/$arch" --triple "$arch-apple-macosx15.0")
  "${build[@]}"
  apps+=("$("${build[@]}" --show-bin-path)/$name")
  CGO_ENABLED=0 GOOS=darwin GOARCH="${arch/x86_64/amd64}" go build -trimpath -ldflags "-s -w" -o "$work/tool-$arch" .
  tools+=("$work/tool-$arch")
done
app="$PWD/$to/$name.app"
mkdir -p "$work/AppIcon.iconset" "$app/Contents/MacOS" "$app/Contents/Resources"
icon="Resources/$name.png"
for size in 16 32 128 256 512; do
  sips -z "$size" "$size" "$icon" --out "$work/AppIcon.iconset/icon_${size}x${size}.png" >/dev/null
  sips -z "$((size * 2))" "$((size * 2))" "$icon" --out "$work/AppIcon.iconset/icon_${size}x${size}@2x.png" >/dev/null
done
iconutil -c icns "$work/AppIcon.iconset" -o "$app/Contents/Resources/AppIcon.icns"
cp mac/Resources/Info.plist "$app/Contents/"
/bin/rm -rf "$app/Contents/Resources/Art"
cp -R mac/Resources/Art "$app/Contents/Resources/Art"
cp blender/flock_render.py "$app/Contents/Resources/"
lipo -create "${apps[@]}" -output "$app/Contents/MacOS/$name"
# The symbols name every folder of the Mac it was built on.
strip -S -x "$app/Contents/MacOS/$name" 2>/dev/null
lipo -create "${tools[@]}" -output "$app/Contents/MacOS/flock-render"
codesign --force --sign - "$app/Contents/MacOS/flock-render"
codesign --force --sign - "$app"
codesign --verify --strict "$app"
echo "$app ($(lipo -archs "$app/Contents/MacOS/$name"), flock-render $(lipo -archs "$app/Contents/MacOS/flock-render"))"
