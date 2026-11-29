# OVA2Root

Linux və Windows virtual maşınlarının parollarını offline dəyişmək üçün Bash alətləri.

## Alətlər

- `script_linux.sh` — Linux root parolunu dəyişir.
- `script_windows.sh` — Windows Administrator hesabının parolunu sıfırlayır.

## Tələblər

Linux sistemində aşağıdakı alətlər quraşdırılmalıdır:

- `qemu-utils`
- `libguestfs-tools`
- `virtualbox`
- `chntpw`
- `hivexregedit`

## İstifadə

```bash
chmod +x script_linux.sh script_windows.sh
```

**Linux:**
```bash
./script_linux.sh linux.ova
./script_linux.sh linux.ova newpassword
```

**Windows:**
```bash
./script_windows.sh windows.ova
./script_windows.sh windows.ova newpassword
```

Nəticədə dəyişdirilmiş virtual maşın `_1.ova` adı ilə yaradılır.[
