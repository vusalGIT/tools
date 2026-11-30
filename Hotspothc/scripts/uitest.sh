#!/bin/sh
# Runs the widget interaction test on a headless GTK display (nothing is shown,
# no system command is executed).
set -eu
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
mkdir "$tmp/config" "$tmp/state"
gtk4-broadwayd -a 127.0.0.1 -p 8097 :17 >"$tmp/broadway.log" 2>&1 &
broadway=$!
trap 'kill $broadway 2>/dev/null || true' EXIT
HOTSPOTHC_UI_TEST=1 XDG_CONFIG_HOME="$tmp/config" XDG_STATE_HOME="$tmp/state" \
    GDK_BACKEND=broadway BROADWAY_DISPLAY=:17 GSK_RENDERER=cairo \
    timeout 600 go test -count=1 -v -run Interaction ./internal/ui
