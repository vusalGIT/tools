#!/bin/sh
# Removes the installed files. Settings in your home directory are kept.
#   ./uninstall.sh              remove Hotspothc
#   ./uninstall.sh --old        remove the app under its former name (CachyFi)
#   add --dry-run to only print what would be removed
set -eu

old=
dry=
for arg in "$@"; do
    case "$arg" in
        --old) old=1 ;;
        --dry-run) dry=1 ;;
        *) echo "Unknown option: $arg" >&2; exit 2 ;;
    esac
done

if [ "$(id -u)" = 0 ]; then
    echo "Run as your normal user; sudo is used only for removing files." >&2
    exit 1
fi

if [ -n "$old" ]; then
    name=cachy-hotspot
    helper=cachy-hotspot-helper
    id=io.github.cachyhotspot
else
    name=hotspothc
    helper=hotspothc-helper
    id=io.github.hotspothc
fi

# Removing the helper while its changes are applied would strand them.
if [ -e "/var/lib/$name/helper.json" ] || [ -e "/var/lib/$name/apsta.json" ]; then
    echo "Firewall changes are still applied. Open the app and press Stop / Clean up first." >&2
    exit 1
fi
if [ -e "${XDG_STATE_HOME:-$HOME/.local/state}/$name/hotspot.json" ]; then
    echo "A hotspot is still recorded. Open the app and press Stop / Clean up first." >&2
    exit 1
fi
if pgrep -x "$name" >/dev/null 2>&1; then
    echo "$name is running. Close it first." >&2
    exit 1
fi

run() {
    if [ -n "$dry" ]; then
        echo "would run: $*"
    else
        sudo "$@"
    fi
}

unit="/etc/systemd/system/$name-cleanup.service"
if [ -e "$unit" ]; then
    run systemctl disable "$name-cleanup.service"
    run rm -f -- "$unit"
    run systemctl daemon-reload
fi

# Fixed file names only; nothing is removed recursively.
run rm -f -- \
    "/usr/local/bin/$name" \
    "/usr/local/lib/$name/$helper" \
    "/usr/local/share/applications/$id.desktop" \
    "/usr/share/polkit-1/actions/$id.policy" \
    "/usr/local/lib/$name/$name-probe" \
    "/usr/share/polkit-1/actions/$id.probe.policy"
for dir in "/usr/local/lib/$name" "/var/lib/$name"; do
    # The traffic history is kept; only empty directories are removed.
    if [ -d "$dir" ] && [ -z "$(ls -A "$dir")" ]; then
        run rmdir -- "$dir"
    fi
done
echo "Done."
