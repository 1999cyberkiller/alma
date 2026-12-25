#!/bin/bash
set -euo pipefail

# Only build on macOS — AX + ScreenCaptureKit are Apple-only.
if [[ "$(uname)" != "Darwin" ]]; then
    echo "Skipping Alma Computer Use build (not macOS)"
    exit 0
fi

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
APP_DIR="$SCRIPT_DIR/Alma Computer Use.app"
MACOS_DIR="$APP_DIR/Contents/MacOS"
PLIST_SRC="$SCRIPT_DIR/Info.plist"
PLIST_DST="$APP_DIR/Contents/Info.plist"
SRC_DIR="$SCRIPT_DIR/src"

mkdir -p "$MACOS_DIR"
cp "$PLIST_SRC" "$PLIST_DST"

SOURCES=(
    "$SRC_DIR/main.swift"
    "$SRC_DIR/Protocol.swift"
    "$SRC_DIR/FeatureFlags.swift"
    "$SRC_DIR/ElementStore.swift"
    "$SRC_DIR/AXBridge.swift"
    "$SRC_DIR/EventDispatch.swift"
    "$SRC_DIR/RemoteControl.swift"
    "$SRC_DIR/LockScreen.swift"
    "$SRC_DIR/RemoteSession.swift"
    "$SRC_DIR/RemoteScroll.swift"
    "$SRC_DIR/RemoteWindows.swift"
    "$SRC_DIR/DisplayModes.swift"
    "$SRC_DIR/FocusStealth.swift"
    "$SRC_DIR/ActionCursor.swift"
    "$SRC_DIR/AppStateDiff.swift"
    "$SRC_DIR/TypeVerification.swift"
    "$SRC_DIR/VictimObservation.swift"
    "$SRC_DIR/AppCommandRegistry.swift"
    "$SRC_DIR/ForbiddenTargets.swift"
    "$SRC_DIR/MenuShortcuts.swift"
    "$SRC_DIR/VisualIndex.swift"
    "$SRC_DIR/WindowList.swift"
    "$SRC_DIR/AppUsage.swift"
    "$SRC_DIR/Capture.swift"
    "$SRC_DIR/Overlay.swift"
    "$SRC_DIR/PIPWindow.swift"
    "$SRC_DIR/MCPServer.swift"
    "$SRC_DIR/AppshotEvents.swift"
    "$SRC_DIR/BareModifierMonitor.swift"
    "$SRC_DIR/Appshot.swift"
    "$SRC_DIR/Daemon.swift"
)

# Frameworks used:
#   AppKit                — NSWorkspace / NSRunningApplication / NSBitmapImageRep
#   ApplicationServices   — AXUIElement & friends
#   CoreGraphics          — CGWindowID, CGRect, CGEvent (physical click path)
#   CoreServices          — Spotlight / NSMetadataQuery for list_apps recency
#   ScreenCaptureKit      — Window-scoped screenshots (macOS 12.3+, new API 14+)
FRAMEWORKS=(-framework AppKit -framework ApplicationServices -framework AVFoundation -framework Carbon -framework IOKit -framework CoreGraphics -framework CoreMedia -framework CoreServices -framework CoreVideo -framework ImageIO -framework Network -framework ScreenCaptureKit -framework Security -framework Vision)

# macOS 13 floor gives us the full set of AX/SCK APIs we need without
# writing separate legacy code paths. Alma itself already targets recent
# macOS.
TARGET_OS=13.0

build_arch() {
    local arch="$1"
    local out="$2"
    echo "Building AlmaComputerUse for $arch..."
    swiftc "${SOURCES[@]}" \
        "${FRAMEWORKS[@]}" \
        -target "${arch}-apple-macosx${TARGET_OS}" \
        -O -o "$out"
}

build_arch arm64   "$MACOS_DIR/AlmaComputerUse-arm64"
build_arch x86_64  "$MACOS_DIR/AlmaComputerUse-x86_64"

echo "Creating universal binary..."
lipo -create \
    "$MACOS_DIR/AlmaComputerUse-arm64" \
    "$MACOS_DIR/AlmaComputerUse-x86_64" \
    -output "$MACOS_DIR/AlmaComputerUse"
rm "$MACOS_DIR/AlmaComputerUse-arm64" "$MACOS_DIR/AlmaComputerUse-x86_64"
chmod +x "$MACOS_DIR/AlmaComputerUse"

# Ad-hoc sign so macOS reads the Info.plist usage strings and assigns a stable
# TCC identity. Real release builds are re-signed with Alma's Developer ID by
# electron-builder when the whole app is notarised.
echo "Signing Alma Computer Use.app..."
codesign --force --sign - --identifier me.cyberkiller1999.astra.desk.computer-use "$APP_DIR"

echo "Done: $APP_DIR ($(lipo -info "$MACOS_DIR/AlmaComputerUse"))"
