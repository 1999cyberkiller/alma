#!/usr/bin/env bash
# Run this checkout beside an installed Astra without sharing anything with it.
#
# Plain `go run .` attaches to whatever answers on port 24001 and opens the
# installed app's chats, and parts of the server always use ~/.config/astra-app and
# ~/.astra-app. So the app runs with its own HOME, data folder and port. Agents it
# starts see that HOME too: they are not signed in, and git has no identity.
#
#   scripts/dev-isolated.sh            build what is missing, run the desktop app
#   scripts/dev-isolated.sh --server   the backend only (Web UI if it is built)
#   scripts/dev-isolated.sh --build    rebuild first
#
# ALMA_DEV_HOME (default ~/.astra-app-dev-home) and ALMA_PORT (default 25001) can be
# set. Delete ALMA_DEV_HOME to start over.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
dev_home=${ALMA_DEV_HOME:-$HOME/.astra-app-dev-home}
port=${ALMA_PORT:-25001}
server_only=0 rebuild=0
for arg in "$@"; do
    case $arg in
        --server) server_only=1 ;;
        --build) rebuild=1 ;;
        *) echo "unknown option: $arg (use --server or --build)" >&2; exit 2 ;;
    esac
done

if [ "$port" = 23001 ] || [ "$port" = 24001 ]; then
    echo "port $port is the installed Alma's or Astra's; pick another ALMA_PORT" >&2
    exit 1
fi
if (exec 3<>"/dev/tcp/127.0.0.1/$port") 2>/dev/null; then
    echo "port $port is in use; stop what runs there or set ALMA_PORT" >&2
    exit 1
fi

# Build with the real HOME, so the Go and pnpm caches are reused.
cd "$repo"
[ -d node_modules ] || pnpm install --frozen-lockfile
if [ $rebuild = 1 ] || [ ! -f bin/server.mjs ]; then pnpm build:server; fi
app=$repo/desktop-native/build/dev/astra-app-dev
if [ $server_only = 0 ]; then
    mkdir -p "$(dirname "$app")"
    (cd desktop-native && go build -o "$app" .)
fi

mkdir -p "$dev_home/data"
echo "Astra dev: port $port, data in $dev_home"
run=(env -u XDG_CONFIG_HOME -u XDG_DATA_HOME -u XDG_CACHE_HOME
    HOME="$dev_home" ALMA_DATA_DIR="$dev_home/data" ALMA_PORT="$port"
    ALMA_NATIVE_IDENTIFIER=dev.astra-app.isolated
    ALMA_NO_ELECTRON_IMPORT=1 ALMA_FA6_NO_CLI=1)
if [ $server_only = 1 ]; then
    web=$repo/desktop-native/build/web
    [ -f "$web/index.html" ] && run+=(ALMA_WEB_DIR="$web")
    exec "${run[@]}" ALMA_APP_PATH="$repo" node bin/server.mjs
fi
cd desktop-native
exec "${run[@]}" "$app"
