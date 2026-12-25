#!/bin/bash
set -euo pipefail

# Only build on macOS
if [[ "$(uname)" != "Darwin" ]]; then
    echo "Skipping CalTool build (not macOS)"
    exit 0
fi

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
APP_DIR="$SCRIPT_DIR/CalTool.app"
MACOS_DIR="$APP_DIR/Contents/MacOS"
SRC=("$SCRIPT_DIR/src/main.swift" "$SCRIPT_DIR/src/days.swift")
PLIST_SRC="$SCRIPT_DIR/Info.plist"
PLIST_DST="$APP_DIR/Contents/Info.plist"

mkdir -p "$MACOS_DIR"

# Copy Info.plist
cp "$PLIST_SRC" "$PLIST_DST"

# Build for arm64
echo "Building CalTool for arm64..."
swiftc "${SRC[@]}" -framework EventKit -target arm64-apple-macosx12.0 -O -o "$MACOS_DIR/CalTool-arm64"

# Build for x86_64
echo "Building CalTool for x86_64..."
swiftc "${SRC[@]}" -framework EventKit -target x86_64-apple-macosx12.0 -O -o "$MACOS_DIR/CalTool-x86_64"

# Create universal binary
echo "Creating universal binary..."
lipo -create "$MACOS_DIR/CalTool-arm64" "$MACOS_DIR/CalTool-x86_64" -output "$MACOS_DIR/CalTool"

# Clean up single-arch binaries
rm "$MACOS_DIR/CalTool-arm64" "$MACOS_DIR/CalTool-x86_64"
chmod +x "$MACOS_DIR/CalTool"

# Sign the app bundle so macOS binds Info.plist (required for permission prompts)
echo "Signing CalTool.app..."
codesign --force --sign - --identifier me.cyberkiller1999.astra.desk.caltool "$APP_DIR"

echo "Done: $APP_DIR ($(lipo -info "$MACOS_DIR/CalTool"))"
