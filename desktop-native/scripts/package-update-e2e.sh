#!/bin/sh
# End-to-end check of packaging and the native updater on macOS
# (PACKAGING.md): packages version A and B, installs A in a temporary
# folder, serves B's release folder on 127.0.0.1, has A update itself to B
# through the real bundle (download, sha512, ditto, plutil and codesign
# checks, the swap helper), then self-tests the swapped-in B.
#   scripts/package-update-e2e.sh ~/alma-srv
set -eu
repo=${1:?usage: package-update-e2e.sh <alma repo>}
cd "$(dirname "$0")/.."
a=${ALMA_E2E_FROM:-0.0.1}
b=${ALMA_E2E_TO:-0.0.2}
t=$(mktemp -d "${TMPDIR:-/tmp}/alma-pack-e2e.XXXXXX")
trap 'kill $srv 2>/dev/null || true; rm -rf "$t"' EXIT
go build -o "$t/almapack" ./cmd/almapack
"$t/almapack" -repo "$repo" -version "$a" -out "$t/a" -skip-feed
"$t/almapack" -repo "$repo" -version "$b" -out "$t/b"
mkdir -p "$t/install"
ditto "$t/a/app/darwin-arm64/Duruo.app" "$t/install/Duruo.app"
port=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')
python3 -m http.server --bind 127.0.0.1 "$port" --directory "$t/b/release" >"$t/http.log" 2>&1 &
srv=$!
sleep 1
app="$t/install/Duruo.app"
echo "== $a: --self-test --update http://127.0.0.1:$port/"
"$app/Contents/MacOS/Duruo" --self-test --update "http://127.0.0.1:$port/"
i=0
while [ "$(plutil -extract CFBundleShortVersionString raw -o - "$app/Contents/Info.plist")" != "$b" ]; do
  i=$((i+1)); [ $i -lt 100 ] || { echo "not swapped in"; ls -la "$t/install"; exit 1; }
  sleep 0.2
done
echo "== swapped in: $(plutil -extract CFBundleShortVersionString raw -o - "$app/Contents/Info.plist")"
codesign --verify --deep --strict --verbose=1 "$app"
sleep 1
left=$(ls -A "$t/install")
[ "$left" = "Duruo.app" ] || { echo "left behind: $left"; exit 1; }
echo "== $b: --self-test"
HOME="$t/home" "$app/Contents/MacOS/Duruo" --self-test
echo "== feed requests:"; cat "$t/http.log"
echo "PASS: $a -> $b"
