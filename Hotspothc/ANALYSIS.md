# TwinFi analizi

Mənbə: `../twinfi/` (yalnız oxunub, dəyişdirilməyib). Python CLI (`twinfi_cli`) + GTK4/libadwaita GUI (`twinfi_gui`).
Əsas hotspot, avadanlıq, konfiqurasiya və GUI modulları oxunub; USB tövsiyələri, paketləmə, tray və testlər yalnız sənədlər/struktur səviyyəsində nəzərdən keçirilib.

## Hotspot necə yaradılır
`services/hotspot.py` strategiyaları sıra ilə sınayır (`net/strategies.py`):

| Strategiya | Necə işləyir | Wi-Fi qalır? |
|---|---|---|
| `hostapd` | virtual AP interfeysi + hostapd + dnsmasq + öz NAT qaydaları | bəli |
| `nmcli` | virtual interfeys + NetworkManager `ipv4.method=shared` | bəli |
| `p2p` | wpa_supplicant Wi-Fi Direct qrupu, ayrıca kanalda | bəli |
| `nmcli-single` | NM hotspot birbaşa Wi-Fi kartında | xeyr (`--allow-disconnect`) |

Hər addım `Transaction`-a "geri al" əməliyyatı yazır; xəta olarsa hər şey geri qaytarılır.

## Interfeys seçimi
`iw dev` oxunur; profildə interfeys verilməyibsə, aktiv Wi-Fi bağlantısı olan (sonra UP olan) kart seçilir.
İmkanlar `iw phy <phy> info`-dakı *valid interface combinations* hissəsindən çıxarılır: AP+managed eyni vaxtda mümkündürmü, `#channels <= 1` olarsa AP, STA kanalını bölüşməlidir.
DFS, `no IR` və 6 GHz kanallarında AP açılmır.

## İnternet paylaşımı
hostapd/p2p rejimlərində: toqquşmayan alt şəbəkə, dnsmasq (DHCP/DNS), `ip_forward`, firewalld / iptables / nftables NAT. NM rejimlərində bunu `ipv4.method=shared` edir.

## Profillər və konfiqurasiya
- `/etc/twinfi/config.json` (hamı oxuyur) və `/etc/twinfi/secrets.json` (0600, root).
- İşləmə vəziyyəti `/run/twinfi/state.json`.
- NM profili `/run/NetworkManager/system-connections`-a müvəqqəti keyfile kimi yazılır; parol komanda arqumentində görünmür.

## İstifadəçi interfeysi
CLI: detect/start/stop/status/config/profile/clients/qr/usb/service. GUI: Hotspot, Devices, Settings səhifələri, tray, QR paylaşımı. GUI CLI-ni `pkexec` ilə çağırır (start/stop/config hamısı root).

## Bu sistemdə müşahidə olunanlar (2026-11-30)
- Intel AX201 (`iwlwifi`), `wlan0`; NetworkManager 1.58 + wpa_supplicant.
- AP + managed yalnız `#channels <= 1` kombinasiyasında: **hotspot Wi-Fi ilə eyni kanalda olmalıdır**.
- İki kanal yalnız P2P-GO üçün mümkündür.
- UFW aktivdir (`DEFAULT_INPUT/FORWARD_POLICY=DROP`): qayda olmadan DHCP/DNS və yönləndirmə bloklanır.
- Cari istifadəçiyə NM polkit icazələri (`network-control`, `wifi.share.protected`, `settings.modify.system`) root-suz verilib.

## CachyOS/NetworkManager üçün fərqli implementasiya
| TwinFi | Hotspothc |
|---|---|
| Bütün start/stop root-la | `nmcli` adi istifadəçi ilə; root yalnız firewall üçün |
| hostapd, p2p, virtual interfeys, öz dnsmasq/NAT | NM `shared` hotspot kartın özündə |
| Keyfile `/run`-a (root) | `nmcli connection add save no`, parol `passwd-file /dev/stdin` |
| Python + GTK/libadwaita | Go + GTK4 (`gotk4`) |

## Virtual interfeys cəhdinin nəticəsi (2026-11-30)
`cachyap0` (`type __ap`) yaradıldı, amma kernel onu UP etməyə `EBUSY` qaytardı:

```
NetworkManager: platform-linux: do-change-link: failure 16 (Device or resource busy)
wpa_supplicant: Could not set interface cachyap0 flags (UP): Device or resource busy
NetworkManager: Couldn't initialize supplicant interface
```
Kernel logunda əlavə məlumat yox idi; dəqiq daxili səbəb müəyyən edilməyib. Bu yol silindi.
Wi-Fi-ı saxlamaq üçün mümkün gələcək variant: TwinFi-dəki kimi NM-dən kənarda saxlanan interfeys + hostapd (paket quraşdırılması və ayrıca sınaq tələb edir; işləyəcəyinə zəmanət yoxdur).

## Mövcud bağlantını qorumaq qaydası
Hotspot yalnız NetworkManager vəziyyəti `30 (disconnected)` olan və eyni phy-də aktiv interfeysi olmayan kartda açılır; aktivləşdirmədən əvvəl təkrar yoxlanılır. Tətbiq `disconnect`, `connection down` və ya başqasının profilinə `up` çağırmır (testlərlə yoxlanılır).

## Götürülməyənlər
Wi-Fi Direct, hostapd müştəri idarəsi, MAC filtri, sürət limiti, watcher, autostart, QR, tray.

## GUI texnologiyasının seçimi
| Variant | Qiymətləndirmə |
|---|---|
| Wails | WebKitGTK + adətən Node/npm frontend: əlavə asılılıq |
| Fyne | stabil, amma öz çəkdiyi OpenGL interfeys (native deyil), çoxlu Go modulu, Wayland üçün ayrıca build teqi |
| **gotk4 (GTK4)** | **seçildi**: native Wayland/X11, `gtk4` artıq quraşdırılıb, yeni sistem paketi tələb etmədi. Çatışmazlıq: ilk build ~10 dəqiqə (cgo) |

## Arxitektura
```
GUI (adi istifadəçi)  ── internal/ui
      │
internal/hotspot  ── plan → start/stop/status, vəziyyət faylı
      ├── nmcli, iw (root-suz)
      └── pkexec hotspothc-helper (yalnız lazım olanda)
                 UFW qaydaları, "yalnız lokal" nft bloku
```

## AP+STA implementasiyası (v0.2.0)
TwinFi-nin hostapd strategiyasının ideyası (interfeys yaradılmazdan əvvəl NM-dən kənarlaşdırma) Go ilə yenidən yazılıb; kod köçürülməyib. Fərqlər: hər resurs yaradılmazdan əvvəl qeyd olunur və silinməzdən əvvəl sahibliyi yoxlanılır; station interfeysi yalnız oxunur; nəzarətçi bağlantı itəndə hotspot-u yenidən qurmur, silir. Real avadanlıqda sınanmayıb.
