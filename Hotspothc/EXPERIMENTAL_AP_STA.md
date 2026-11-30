# Eksperimental: Wi-Fi-ı saxlayaraq hotspot (virtual interfeys + hostapd)

Vəziyyət (2026-11-30): AP+STA tam yazılıb (`internal/apsta`) və yalnız saxta sistemdə test edilib; **real avadanlıqda heç nə işə salınmayıb**. Cari davranış [README.md](README.md)-dədir; aşağıdakı 5-ci və sonrakı bölmələr tarixi plandır.

## 1. Adapterin imkanları

Intel AX201, `iwlwifi`/`iwlmvm`, firmware 89.b20dcd1f.0, kernel 7.3.6-3-cachyos.

```
valid interface combinations:
 * #{ managed } <= 1, #{ P2P-client, P2P-GO } <= 1, #{ P2P-device } <= 1,
   total <= 3, #channels <= 2
 * #{ managed } <= 1, #{ AP, P2P-client, P2P-GO } <= 1, #{ P2P-device } <= 1,
   total <= 3, #channels <= 1
```

- `wlan0` (managed) + P2P-device + bir AP: ikinci kombinasiyaya uyğundur, **kağız üzərində mümkündür**.
- AP yalnız `XUMAR`-ın kanalında ola bilər (hazırda kanal 1, 2412 MHz).
- **İki `managed` interfeys mümkün deyil** (`managed <= 1`). Bu, aşağıdakı EBUSY analizi üçün vacibdir.
- İki kanal yalnız P2P-GO ilə mümkündür (birinci kombinasiya).

## 2. Əvvəlki EBUSY

### Sübut olunanlar
- `cachyap0` `type __ap` ilə yaradıldı.
- NetworkManager 1.58.1 onu dərhal götürdü (`unmanaged -> unavailable`, `managed-type: 'external'`).
- Linki qaldırmaq `Device or resource busy` verdi (NM və `wpa_supplicant`).
- Köhnə kod interfeysi yaratmazdan **əvvəl** NM-dən kənarda saxlamırdı.

### Mənbə kodundan
- Linux v7.3.6: `cfg80211_check_combinations` heç bir kombinasiya uyğun gəlməyəndə `-EBUSY` qaytarır; `ieee80211_open` bu yoxlamanı link qaldırılanda edir.
- NetworkManager 1.58.1, `nm-device-wifi.c` `deactivate()`: interfeys station rejimində deyilsə, onu station-a çevirib yenidən qaldırır.

### Aparıcı fərziyyə (sübut olunmayıb)
NM və ya başqa komponent `cachyap0`-ı station rejiminə keçirib. Onda iki `managed` olur və kernel `EBUSY` qaytarır.

**Lehinə:** xətanın kodu və vaxtı uyğundur; bir kanallı halda AP + managed + P2P-device kombinasiyaya sığır, yəni AP tipində imtina gözlənilmirdi.

**Əleyhinə / boşluq:** `deactivate()` NM-də `managed-type: FULL` yolunda çağırılır, logda isə `external` yazılıb. Interfeysin xəta anındakı tipi qeydə alınmayıb. `iwlmvm`-in interfeys əlavə edərkən özünün imtina etməsi də istisna olunmayıb.

Nəticə: **səbəb məlum deyil**. 5-ci bölmədəki 0A sınağı onu ayırd etməyə kömək edər.

## 3. Digər layihələrlə müqayisə

| | TwinFi | linux-wifi-hotspot (`create_ap`) | wifi-hotspot (keanehatescoding) | hotspot-linux | Əvvəlki CachyFi |
|---|---|---|---|---|---|
| AP proqramı | hostapd (NM variantı da var) | hostapd | hostapd, ehtiyat P2P-GO | NM profili | NM profili |
| NM-dən kənarda saxlama | **interfeys yaradılmazdan əvvəl** `unmanaged` | yaratdıqdan sonra, qaldırmazdan əvvəl `unmanaged` | `nmcli device set ap0 managed no` | yoxdur | yoxdur |
| Ayrıca MAC | bəli | lazım olduqda | bəli | bəli (yaradılarkən) | bəli (sonradan) |
| Kanal | STA ilə eyni | STA ilə eyni | STA ilə eyni, dəyişəndə yenidən qurur | STA ilə eyni | STA ilə eyni |
| DHCP/NAT | öz dnsmasq + firewall | öz dnsmasq + iptables | dnsmasq + iptables | NM `shared` | NM `shared` |
| AX201-də sınaq | README AX200-ü qeyd edir; AX201 yoxdur | yoxlamamışam | README nümunəsi başqa çipdir (rtw89) | README-yə görə interfeys addımı sınanmayıb | uğursuz |

hostapd istifadə edən üç layihənin hamısı AP interfeysini NM-in idarəsindən çıxarır. Əvvəlki cəhdimizdə bu yox idi.

Mənbələr: `../twinfi/twinfi_cli/net/{strategies,iface,nm}.py`, [linux-wifi-hotspot](https://github.com/lakinduakash/linux-wifi-hotspot), [wifi-hotspot](https://github.com/keanehatescoding/wifi-hotspot), [hotspot-linux](https://github.com/incogcyberpunk/hotspot-linux).

## 4. Mümkündürmü?

Elan olunan imkanlara görə **mümkün ola bilər**, zəmanət yoxdur. Qərar 0A və 0B nəticələrindən asılıdır.

## 5. Mərhələ 0A: `hotspothc-probe` (yazılıb, real sistemdə İCRA EDİLMƏYİB)

Əvvəlki əl ilə komandalar bu alətlə əvəz olunub (`internal/probe`). Yalnız saxta sistemdə test edilib.

Quraşdırma (defolt olaraq quraşdırılmır): `./install.sh --experimental`. Yalnız oxuyan ilkin yoxlama root-suz: `./bin/hotspothc-probe -plan -iface wlan0`. Sınaq: GUI-də bloklama mesajının altındakı "AP+STA diaqnostikası" düyməsi, təsdiq və administrator parolu.

Ardıcıllıq: ilkin yoxlama (eyni radioda başqa interfeys olmamalıdır) → `/run/NetworkManager/conf.d/90-hotspothc-probe.conf` (mövcud fayl üzərinə yazılmır) → `nmcli general reload conf` → qaydanın qəbulu → `iw phy <phy> interface add hcap0 type __ap addr <MAC>` → tip və MAC → NM-də təxminən 3 saniyə **sabit** `unmanaged` (deyilsə, qaldırılmır) → `ip link set dev hcap0 up` → rollback. Hər mərhələdə SSID, BSSID, tezlik və `carrier_changes` sayğacı müqayisə olunur; fərq varsa dayanır.

### `XUMAR` necə qorunur və hansı hallarda kəsilə bilər

**Qoruma texniki zəmanət deyil.** Alət `wlan0`-a yazan komanda işlətmir və dəyişikliyi **aşkar edib** dayanır; kəsilmənin qarşısını ala bilmir və bağlantını özü bərpa etmir. Mümkün səbəblər:

- `reload conf` NetworkManager-in **bütün** konfiqurasiyasını yenidən oxuyur; diskdə əvvəldən gözləyən başqa dəyişikliklər də tətbiq oluna bilər;
- interfeys yaratmaq və ya qaldırmaq sürücü/firmware xətası və ya sıfırlanması yarada bilər (`iwlwifi`-də sınanmayıb);
- radio paylaşıldığı üçün qısa gecikmə və ya paket itkisi (yoxlamalar bunu görmür);
- sınaqla əlaqəsiz rouminq (alət bunu da dəyişiklik sayıb dayanır).

| Hesabatdakı nəticə | Mənası |
|---|---|
| `ayağa qalxdı (tip AP)` | Bu şəraitdə interfeys qalxır. Əvvəlki `EBUSY`-nin səbəbini sübut etmir, `hostapd`-ni də yoxlamır |
| `ayağa qalxmadı … busy (tip AP)` | NM-in tip dəyişməsi bu halda səbəb deyil; kernel/sürücü araşdırılmalıdır |
| `interfeys yaradılmadı` | Xəta mətni saxlanılmalıdır |

## 6. Rollback

Alət özü edir. Sahiblik yoxlanılır: `hcap0` yalnız yaradılarkən qeyd olunan `ifindex` eynidirsə silinir; konfiqurasiya yalnız yaradılan faylın özüdürsə (eyni inode) silinir; qovluq yalnız alət yaradıbsa və boşdursa. Sonra reload. `hcap0` silinməsə və ya naməlum interfeys görünsə, fayl qəsdən saxlanılır.

| Hadisə | Nə baş verir |
|---|---|
| Komanda xətası, bağlantı dəyişməsi, proqram panikası | rollback işləyir |
| `SIGINT`, `SIGTERM`, `SIGHUP`, `SIGQUIT`, `SIGPIPE` | nəzərə alınmır, sınaq rollback-lə bitir |
| `SIGKILL`, OOM, donma, elektrik kəsilməsi | **rollback işləmir**; növbəti icra qalığı görüb imtina edir; reboot silir |
| Yoxlama ilə silmə arasında root başqa proses obyekti əvəz edərsə | çox qısa pəncərə qalır |

Əl ilə təmizləmə (yalnız qalığın bu sınaqdan olduğuna əminsinizsə): `sudo iw dev hcap0 del`, sonra `sudo rm /run/NetworkManager/conf.d/90-hotspothc-probe.conf`, sonra `sudo nmcli general reload conf`.

## 7. Mərhələ 0B: `hostapd` yayımı (ayrıca razılıq tələb edir)

0A-nın nəticəsi müzakirə olunmadan başlanmır. Şərt: 0A uğurlu, `XUMAR` kəsilməyib. Alət interfeysi silir, ona görə 0B üçün hazırlıq addımları ayrıca yazılmalıdır; `hostapd` hissəsi belədir: (kanalı `iw dev wlan0 info` ilə yoxlayın, parolu dəyişin):

```sh
iw dev wlan0 link
ls /run/hotspothc-exp.conf
sudo install -m600 /dev/null /run/hotspothc-exp.conf
printf 'interface=hcap0\ndriver=nl80211\nssid=Hotspothc-test\nhw_mode=g\nchannel=1\nieee80211n=1\nwmm_enabled=1\nwpa=2\nwpa_key_mgmt=WPA-PSK\nrsn_pairwise=CCMP\nwpa_passphrase=MUVEQQETI-PAROL\n' | sudo tee /run/hotspothc-exp.conf >/dev/null
iw dev wlan0 link
sudo hostapd /run/hotspothc-exp.conf
```

`ls` → `No such file or directory` olmalıdır. `hostapd` ön planda işləyir; **başqa terminalda** `iw dev wlan0 link` ilə izləyin və kəsilərsə `Ctrl+C` basın. Gözlənilən: `AP-ENABLED`; telefon qoşulub autentifikasiyadan keçir, amma IP almır.

Rollback: `Ctrl+C`, sonra:

```sh
iw dev wlan0 link
sudo rm -- /run/hotspothc-exp.conf
iw dev wlan0 link
```

və interfeys/konfiqurasiyanın silinməsi (6-cı bölmə).

## 8. Mərhələ 0C–0E: DHCP, NAT, firewall

Ayrı-ayrı, hər biri öz rollback-i və razılığı ilə: **0C** yalnız `hcap0`-da ünvan və dnsmasq; **0D** `ip_forward` və öz `nft` NAT cədvəli; **0E** UFW qaydaları. Komandaları hələ yazılmayıb; 0A və 0B nəticəsi olmadan yazılmayacaq.

## 9. Sonrakı kod planı (yalnız 0A–0E uğurlu olarsa)

### Mərhələ 1: ayrıca, söndürülə bilən komponent

- **Defolt olaraq söndürülüb.** `./install.sh --experimental` olmadan quraşdırılmır; GUI-də açar yalnız komponent varsa görünür.
- Ayrı binary `hotspothc-apsta` və ayrı PolicyKit action (`auth_admin`, yadda saxlamadan). Mövcud helper və NM yolu dəyişmir.
- Ayrı paket `internal/apsta`; plan funksiyaları saf və testlidir.
- Silinməsi: binary və policy faylını silmək rejimi tam söndürür.

### Mərhələ 2: başlatma ardıcıllığı

Ön yoxlamalar (biri keçməsə, heç nə dəyişmir): kombinasiyada AP + managed var; `wlan0` qoşuludur; kanal AP üçün icazəlidir (DFS, `no IR`, 6 GHz deyil); `hostapd`, `dnsmasq` var; `hcap0` adı boşdur; alt şəbəkə toqquşmur.

Addımlar, hər biri geri qaytarma ilə, hər biri `/var/lib/hotspothc/apsta.json`-a yazılır:

1. `/run` unmanaged faylı və NM reload
2. `hcap0` yaratmaq, MAC, tipin `AP` qaldığını yoxlamaq
3. hostapd (0600 konfiqurasiya `/run`-da; parol stdin ilə gəlir; SSID hex `ssid2`)
4. Ünvan və yalnız `hcap0`-a bağlı dnsmasq
5. `ip_forward` (əvvəlki dəyəri saxlanır; libvirt artıq açmış ola bilər)
6. Öz `nft` NAT cədvəli; UFW aktivdirsə yalnız öz qaydaları
7. Son yoxlama: `wlan0` eyni SSID-yə qoşuludur və `hcap0` yayımlayır; əks halda hamısı geri qaytarılır

### Mərhələ 3: etibarlılıq

- Nəzarətçi: `wlan0` ayrılsa və ya kanal dəyişsə, hotspot dayandırılır (avtomatik yenidən qurma ilk versiyada yoxdur).
- Suspend/reboot sonrası qalıqlar (xüsusən UFW) üçün "Təmizlə".
- GUI-də "Eksperimental" xəbərdarlığı: sürət bölünür, bağlantı pozula bilər.
- hostapd və dnsmasq-ın systemd müvəqqəti xidməti kimi işə salınması, logların GUI-də göstərilməsi.

### Qəbul meyarları (real avadanlıqda, razılıqla)

Telefon IP alır və internetə çıxır; `XUMAR` 30 dəqiqə kəsilmir; dayandırmadan sonra interfeys, proseslər, `nft` cədvəli, UFW qaydaları, `ip_forward` və NM konfiqurasiyası əvvəlki vəziyyətə qayıdır; hər addımda süni xəta testi tam geri qaytarma verir.

### Bu plana daxil olmayan ehtiyat variant

TwinFi və wifi-hotspot kimi Wi-Fi Direct (P2P-GO). Yalnız `XUMAR` AP-yə icazəsiz kanala keçəndə mənalıdır və ayrıca araşdırma tələb edir.
