#!/bin/bash
set -euo pipefail

# Only build on macOS — the simulator frameworks are Apple-only.
if [[ "$(uname)" != "Darwin" ]]; then
    echo "Skipping SimTool build (not macOS)"
    exit 0
fi

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
APP_DIR="$SCRIPT_DIR/SimTool.app"
MACOS_DIR="$APP_DIR/Contents/MacOS"
SRC="$SCRIPT_DIR/src/main.m"

mkdir -p "$MACOS_DIR"
cp "$SCRIPT_DIR/Info.plist" "$APP_DIR/Contents/Info.plist"

# CoreSimulator and SimulatorKit are private and come with Xcode: they are
# loaded at run time, so nothing here links against them.
FRAMEWORKS=(-framework Foundation -framework AppKit -framework IOSurface -framework CoreImage -framework ImageIO -framework CoreGraphics)
for ARCH in arm64 x86_64; do
    echo "Building SimTool for $ARCH..."
    clang -fobjc-arc -O2 -Wno-deprecated-declarations -Wno-arc-performSelector-leaks -target "$ARCH-apple-macos12.0" "${FRAMEWORKS[@]}" "$SRC" -o "$MACOS_DIR/SimTool-$ARCH"
done

lipo -create "$MACOS_DIR/SimTool-arm64" "$MACOS_DIR/SimTool-x86_64" -output "$MACOS_DIR/SimTool"
rm "$MACOS_DIR/SimTool-arm64" "$MACOS_DIR/SimTool-x86_64"
chmod +x "$MACOS_DIR/SimTool"

# Ad-hoc; electron-builder re-signs during packaging.
codesign --force --sign - --identifier me.cyberkiller1999.astra.desk.simtool "$APP_DIR"

echo "Done: $APP_DIR ($(lipo -info "$MACOS_DIR/SimTool"))"
