# Hotspothc

CachyOS üçün Go ilə yazılmış GTK4 Wi-Fi hotspot meneceri. Həmişə tünd temadadır.

> **Vəziyyət (v0.4.0):** əvvəlki versiyada (0.2.0) AP+STA Intel AX201-də real işə salınıb: `hostapd` başlayıb, bir telefon qoşulub IP alıb, dayandırma təmiz keçib. **0.3.0-ın cihaz siyahısı, trafik statistikası və 8 cihaz limiti real avadanlıqda hələ sınanmayıb.**

## Pəncərə

Başlat/Dayandır, SSID və şifrə, qoşulan cihazların sayı (`3/8`), ümumi trafik, cihaz siyahısı və qoşulmaq üçün QR kod (telefon kamerası ilə oxudulur; **şifrəni ehtiva edir**, ona görə ekranı göstərəndə nəzərə alın). Yazı yalnız problem olanda görünür. İnterfeys, diapazon və paylaşım avtomatik seçilir (internet paylaşılır).

### Cihazlar

- Siyahıda ad, IP, MAC, "Qoşulu"/"Ayrılıb" və trafik (↓ cihazın yüklədiyi, ↑ göndərdiyi).
- **Adı dəyişmək:** adın üzərinə klikləyin, yazın, Enter. Boş buraxsanız, standart ad qayıdır.
- Ad sırası: sizin verdiyiniz → cihazın DHCP adı → MAC.
- "Qoşulu" yalnız radioda assosiasiya olunmuş və parolu qəbul edilmiş cihazdır; köhnə DHCP qeydi sayılmır.
- Bir çox telefon hər şəbəkə üçün ayrıca (bəzən dəyişən) MAC işlədir; MAC dəyişsə, yeni cihaz kimi görünür.

### Trafik statistikası

- Mənbə kernel-in hər stansiya üçün bayt sayğaclarıdır (`iw station dump`), təxmin yoxdur. Firewall qaydaları dəyişdirilmir.
- Cihazla kompüter arasındakı **bütün** trafik sayılır (DNS və yerli trafik daxil), yalnız internet yox.
- MAC ilə saxlanılır, dayandırıb başlatdıqda toplanır, ayrılan cihaz tarixçədə qalır.
- AP+STA-da root nəzarətçi toplayır (tətbiq bağlı olsa da). Cihaz ayrılanda son ~2 saniyənin, qəfil sönmədə son ~10 saniyənin trafiki itə bilər.
- NetworkManager rejimində (boş adapter) **yalnız tətbiq açıq olanda** toplanır.

### 8 cihaz limiti

- AP+STA: `hostapd` `max_num_sta=8`; doqquzuncu qoşula bilmir. Yer ayrılma ilə, səssiz yox olan cihaz üçün təxminən 2 dəqiqədən sonra boşalır.
- NetworkManager rejimində belə parametr yoxdur: nəzarətçi (`hotspothc-limit.service`) artıq (ən yeni) cihazı təxminən 2 saniyə ərzində ayırır.

## Hansı üsul seçilir

**Qayda: tətbiq mövcud bağlantınızı qəsdən kəsmir.** Başlat düyməsinin üstündəki panel əvvəlcədən nə baş verəcəyini göstərir.

| Vəziyyət (üstünlük sırası ilə) | Üsul |
|---|---|
| Boş Wi-Fi adapteri var (tək boş kart və ya ikinci USB adapter) | NetworkManager hotspot (`ipv4.method=shared`) |
| Tək kart Wi-Fi-a qoşulu, kart AP+Station elan edir, kanal AP üçün icazəlidir | **AP+STA**: ayrıca `hcap0` interfeysi + `hostapd`; Wi-Fi qoşulu qalır |
| Qalan hallar (DFS/`no IR` kanalı, kart dəstəkləmir, alət yoxdur) | Başlamır, səbəb göstərilir |

İnternet mənbəyi sistemin standart marşrutudur: mövcud Wi-Fi, Ethernet, USB modem və ya telefonun USB paylaşımı.

## AP+STA necə qurulur

Addımlar (root helper, hər biri qeydə alınır, xəta olsa geri qaytarılır):

1. `/run/NetworkManager/conf.d/90-hotspothc-ap.conf`: NetworkManager `hcap0`-a toxunmasın; `reload conf`
2. `hcap0` (AP tipi, ayrıca MAC) yaradılır və NetworkManager-in onu buraxdığı yoxlanılır
3. `hostapd` (`hotspothc-hostapd.service`) Wi-Fi-ınızın **kanalında**
4. Ünvan, UFW qaydaları (UFW aktivdirsə), `dnsmasq` (`hotspothc-dnsmasq.service`)
5. Paylaşım: `ip_forward` və `nft` cədvəli `ip hotspothc_ap`; yalnız lokal: yönləndirməni bloklayan cədvəl
6. Nəzarətçi (`hotspothc-watch.service`): Wi-Fi itsə və ya kanal/şəbəkə dəyişsə (təxminən 4 saniyə), `hostapd`/`dnsmasq` dayansa, hotspot silinir və səbəb GUI-də göstərilir

Hər mərhələdə Wi-Fi bağlantısı (SSID, BSSID, tezlik, kəsilmə sayğacı) yoxlanılır.

**Zəmanət yoxdur.** `iw list`-in elan etməsi işləyəcəyini sübut etmir. Əvvəlki sadə cəhd (`cachyap0`, NetworkManager-dən kənarlaşdırılmadan) `Device or resource busy` ilə uğursuz olmuşdu; səbəbi sübut olunmayıb. `reload`, interfeys yaradılması və ya sürücü sıfırlanması Wi-Fi-ı qısa və ya uzun müddətə poza bilər. İki rejim eyni radionu bölüşür, sürət azalır.

## Quraşdırma

İki yoldan **yalnız birini** istifadə edin.

**A. Paket (tövsiyə olunur):**

```bash
make package                                   # packaging/arch/hotspothc-*.pkg.tar.zst, heç nə quraşdırmır
sudo pacman -U packaging/arch/hotspothc-*.pkg.tar.zst
# silmək: sudo pacman -R hotspothc
```

**B. Skript:**

```bash
./install.sh        # /usr/local altına
./uninstall.sh      # silmək (--dry-run ilə əvvəlcə baxmaq olar)
```

Quraşdırılanlar: tətbiq, `hotspothc-helper`, menyu girişi, PolicyKit qaydası və `hotspothc-cleanup.service` (yalnız reboot-dan sonra qalan qeyd varsa işləyir).

Asılılıqlar: `gtk4 networkmanager wpa_supplicant dnsmasq hostapd nftables iw iproute2 polkit`. Build üçün `go gcc make pkgconf`. `dnsmasq` və `hostapd` xidmətlərini ayrıca aktiv **etməyin**.

## İstifadə

1. Menyudan **Hotspothc**.
2. SSID və parol (8–63 ASCII simvol).
3. **Başlat**, administrator parolu.
4. **Dayandır**. Yarımçıq qalıbsa düymə **Təmizlə** olur. Düymə qeyri-aktivdirsə, səbəb altında yazılır.

Pəncərəni bağlamaq hotspot-u dayandırmır.

Terminaldan (istəyə bağlı):

```bash
hotspothc --check                          # yalnız oxuyur
hotspothc --start                          # saxlanmış parametrlərlə
hotspothc --stop
```

## Nə dəyişdirilir və necə təmizlənir

| Resurs | Silinməsi |
|---|---|
| NM profili `hotspothc` (yalnız yaddaşda) | Dayandır / reboot |
| `hcap0`, `/run` faylları, müvəqqəti systemd xidmətləri, `nft` cədvəlləri, `ip_forward` | Dayandır / reboot |
| UFW qaydaları (şərh `hotspothc`) | Dayandır; reboot-dan sonra `hotspothc-cleanup.service` |

Helper yalnız qeyd etdiyi resurslara toxunur: `hcap0` yalnız MAC uyğun gəlirsə, konfiqurasiya yalnız öz işarəsini daşıyırsa silinir; əvvəldən mövcud UFW qaydası və `nft` cədvəli saxlanılır. Qeydlər: `/var/lib/hotspothc/`.

Cihaz məlumatları:

- Verdiyiniz adlar: `~/.local/state/hotspothc/names.json` (0600)
- AP+STA statistikası: `/var/lib/hotspothc/stats.json` (root yazır, yalnız sizin qrupunuz oxuyur)
- NetworkManager rejiminin statistikası: `~/.local/state/hotspothc/stats.json` (0600)

Silmə skripti statistikanı saxlayır.

Parol komanda arqumentlərində, qeydlərdə və daimi profillərdə yoxdur. AP+STA zamanı `hostapd` üçün `/run/hotspothc-ap/hostapd.conf` (yalnız root oxuyur, yaddaşda) saxlanılır. Tətbiqin öz parametrləri `~/.config/hotspothc/settings.json` (0600, "Parolu yadda saxla" aktivdirsə açıq mətn).

## Problemlərin həlli

| Problem | Həll |
|---|---|
| "mövcud bağlantı kəsilərdi" | Altındakı səbəbi oxuyun. 5 GHz DFS/`no IR` kanalındasınızsa, 2.4 GHz şəbəkəyə qoşulun; və ya ikinci adapter |
| "NetworkManager … idarə edir; qaldırılmadı" | `unmanaged` qaydası tətbiq olunmayıb; heç nə dəyişməyib |
| `Device or resource busy`, "hostapd yayıma başlamadı" | Sürücü bu kombinasiyanı qəbul etmir; mesajdakı `hostapd` loglarını saxlayın |
| Hotspot özü söndü | Paneldəki səbəbə baxın (Wi-Fi itdi, kanal dəyişdi) |
| Cihaz IP almır | `sudo ufw status` (`hotspothc` qaydaları), `journalctl -u hotspothc-dnsmasq` |
| IP var, internet yoxdur | İnternet mənbəyi varmı; Docker/VPN firewall-u |
| "artıq mövcuddur; toxunulmur" | Başqa proqramın resursu və ya qalıq; "Təmizlə", olmasa reboot |

Loglar: `journalctl -u 'hotspothc-*' -u NetworkManager -b`.

## Build və testlər

```bash
make build     # bin/
make check     # go test, gofmt, go vet, skript sintaksisi
make uitest    # ekransız GTK-da düymələri basan test (saxta sistem)
make package
```

`gotk4`-ün yaratdığı koddan `conflicting types for built-in function ‘free’` xəbərdarlığı normaldır.

## Nə təsdiqlənib

| | Saxta sistemdə | Real avadanlıqda |
|---|---|---|
| AP+STA başlatma, telefonun qoşulması və IP alması, təmiz dayandırma | bəli | **bəli (v0.2.0, bir dəfə)** |
| Telefonda internet işləməsi, uzunmüddətli stabillik | — | təsdiqlənməyib |
| Cihaz siyahısı, ad dəyişmə, statistika, 8 limit | bəli | **xeyr** |
| NetworkManager hotspot (boş adapter) və onun limit nəzarətçisi | bəli | **xeyr** |
| Reboot-dan sonra təmizləmə | bəli | xeyr |
| GUI düymələri və ad redaktəsi | bəli (ekransız) | — |

## Məhdudiyyətlər

- AP+STA yalnız Wi-Fi-ın kanalında; kanal dəyişəndə hotspot dayanır, avtomatik yenidən qurulmur.
- AP+STA açılışda avtomatik başlamır. WPA3, IPv6, QR, tray, cihaz idarəsi yoxdur.
- firewalld ilə AP+STA nəzərə alınmayıb; Docker `FORWARD DROP` paylaşımı bloklaya bilər.
- Bir kompüterdə bir hotspot.
- İnterfeys yalnız Azərbaycan dilindədir.

Köhnə diaqnostika aləti (`cmd/hotspothc-probe`) quraşdırılmır və paketə daxil deyil; kodu və testləri qalır.

Dizayn qeydləri: [ANALYSIS.md](ANALYSIS.md), [EXPERIMENTAL_AP_STA.md](EXPERIMENTAL_AP_STA.md).
