#!/bin/sh
# Builds as your user, then installs with sudo: the app, its helper, the menu
# entry, the PolicyKit rule and a boot-time cleanup unit.
set -eu
cd "$(dirname "$0")"

if [ "$(id -u)" = 0 ]; then
    echo "Run as your normal user; sudo is used only for copying files." >&2
    exit 1
fi

if ! command -v pacman >/dev/null 2>&1; then
    echo "pacman not found: this installer is for CachyOS/Arch." >&2
    exit 1
fi

missing=
for pkg in go gcc make pkgconf gtk4 networkmanager wpa_supplicant dnsmasq hostapd nftables iw iproute2 polkit sudo; do
    pacman -T "$pkg" >/dev/null 2>&1 || missing="$missing $pkg"
done
if [ -n "$missing" ]; then
    echo "Missing packages. Install them first: sudo pacman -S --needed$missing" >&2
    exit 1
fi

for record in /var/lib/cachy-hotspot/helper.json /var/lib/hotspothc/helper.json /var/lib/hotspothc/apsta.json; do
    if [ -e "$record" ]; then
        echo "A hotspot's firewall changes are still applied. Stop it in the app first." >&2
        exit 1
    fi
done

if pacman -Q hotspothc >/dev/null 2>&1; then
    echo "The hotspothc package is installed; remove it first (sudo pacman -R hotspothc)." >&2
    exit 1
fi

echo "Building (the first GTK build can take about 10 minutes)..."
make build

echo "Installing (sudo)..."
trap 'echo "Installation did not finish. Fix the error above and run ./install.sh again." >&2' EXIT
sudo install -Dm755 bin/hotspothc /usr/local/bin/hotspothc
sudo install -Dm755 bin/hotspothc-helper /usr/local/lib/hotspothc/hotspothc-helper
sudo install -Dm644 data/io.github.hotspothc.desktop /usr/local/share/applications/io.github.hotspothc.desktop
sudo install -Dm644 data/io.github.hotspothc.policy /usr/share/polkit-1/actions/io.github.hotspothc.policy
sudo install -Dm644 data/hotspothc-cleanup.service /etc/systemd/system/hotspothc-cleanup.service
# Earlier versions installed a diagnostic tool; it is no longer shipped.
if [ -e /usr/local/lib/hotspothc/hotspothc-probe ]; then
    sudo rm -f -- /usr/local/lib/hotspothc/hotspothc-probe /usr/share/polkit-1/actions/io.github.hotspothc.probe.policy
fi
sudo systemctl daemon-reload
sudo systemctl enable hotspothc-cleanup.service
trap - EXIT
echo 'Done. Start "Hotspothc" from the application menu.'
if [ -e /usr/local/bin/cachy-hotspot ]; then
    echo 'The old CachyFi app is still installed. Remove it with: ./uninstall.sh --old'
fi
