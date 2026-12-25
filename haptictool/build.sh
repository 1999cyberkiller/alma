#!/bin/bash
set -euo pipefail

# Only build on macOS — NSHapticFeedbackManager is Apple-only.
if [[ "$(uname)" != "Darwin" ]]; then
    echo "Skipping HapticTool build (not macOS)"
    exit 0
fi

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
APP_DIR="$SCRIPT_DIR/HapticTool.app"
MACOS_DIR="$APP_DIR/Contents/MacOS"
SRC="$SCRIPT_DIR/src/main.swift"
PLIST_SRC="$SCRIPT_DIR/Info.plist"
PLIST_DST="$APP_DIR/Contents/Info.plist"

mkdir -p "$MACOS_DIR"

# Copy Info.plist
cp "$PLIST_SRC" "$PLIST_DST"

# Build for arm64
echo "Building HapticTool for arm64..."
swiftc "$SRC" -framework AppKit -target arm64-apple-macosx12.0 -O -o "$MACOS_DIR/HapticTool-arm64"

# Build for x86_64
echo "Building HapticTool for x86_64..."
swiftc "$SRC" -framework AppKit -target x86_64-apple-macosx12.0 -O -o "$MACOS_DIR/HapticTool-x86_64"

# Create universal binary
echo "Creating universal binary..."
lipo -create "$MACOS_DIR/HapticTool-arm64" "$MACOS_DIR/HapticTool-x86_64" -output "$MACOS_DIR/HapticTool"

# Clean up single-arch binaries
rm "$MACOS_DIR/HapticTool-arm64" "$MACOS_DIR/HapticTool-x86_64"
chmod +x "$MACOS_DIR/HapticTool"

# Sign the app bundle (ad-hoc; electron-builder re-signs during packaging)
echo "Signing HapticTool.app..."
codesign --force --sign - --identifier me.cyberkiller1999.astra.desk.haptictool "$APP_DIR"

echo "Done: $APP_DIR ($(lipo -info "$MACOS_DIR/HapticTool"))"
