#!/usr/bin/env bash
#
# reset-win-admin.sh — reset the built-in Administrator password inside a
#                      WINDOWS OVA, then rebuild the OVA as <name>_1.ova
#
# What it does (offline, no boot):
#   * CLEARS the built-in Administrator password (RID 500) and unlocks/enables
#     the account  -> you can log in with a BLANK password
#   * adds a best-effort first-boot RunOnce that sets it to pass123
#
# Windows cannot have a specific password set reliably while offline, so the
# guaranteed result is a blank Administrator password; pass123 is a bonus if
# the first-boot command runs.
#
# Requires: libguestfs-tools (guestmount, virt-win-reg), chntpw, qemu-utils,
#           virtualbox (VBoxManage), ntfs-3g
# Edits a copy — your original .ova is untouched.
#
# Usage:  ./reset-win-admin.sh <windows.ova> [newpassword]

set -euo pipefail

IN="${1:?Usage: $0 <windows.ova> [newpassword]}"
NEWPW="${2:-pass123}"

for t in guestmount virt-win-reg chntpw qemu-img VBoxManage; do
  command -v "$t" >/dev/null || { echo "Missing: $t"; exit 1; }
done

# find_disk <dir> — echo the primary disk image inside an extracted OVA.
# An OVA may store its disk as .vmdk (VMware / VirtualBox default) OR as .vhd,
# .vhdx, .vdi, .img, .raw or .qcow2 (VirtualBox and other exporters can emit
# these). qemu-img and libguestfs auto-detect the format, so we only need to
# LOCATE the file: prefer whatever the .ovf references, else the largest
# non-metadata file in the archive.
find_disk() {
  local dir="$1" ovf base disk href
  ovf="$(find "$dir" -maxdepth 1 -iname '*.ovf' | head -n1)"
  if [[ -n "$ovf" ]]; then
    while IFS= read -r href; do
      base="$(basename "$href")"
      case "${base,,}" in
        *.vmdk|*.vhd|*.vhdx|*.vdi|*.img|*.raw|*.qcow2|*.hdd)
          disk="$(find "$dir" -maxdepth 1 -iname "$base" | head -n1)"
          [[ -n "$disk" ]] && { printf '%s\n' "$disk"; return 0; } ;;
      esac
    done < <(grep -oiE '(ovf:)?href="[^"]+"' "$ovf" | sed -E 's/.*"([^"]+)".*/\1/')
  fi
  # fallback: largest file that isn't OVF/MF/CERT/ISO metadata
  find "$dir" -maxdepth 1 -type f \
      ! -iname '*.ovf' ! -iname '*.mf' ! -iname '*.cert' ! -iname '*.cer' ! -iname '*.iso' \
      -printf '%s\t%p\n' 2>/dev/null | sort -rn | head -n1 | cut -f2-
}

# Keep the working dir on a REAL DISK (next to the input OVA), not on /tmp.
# /tmp is usually tmpfs (RAM-backed); extracting the OVA plus the qcow2 and vmdk
# conversions below would exhaust memory there ("No space left on device").
# Honour an explicit TMPDIR if set, otherwise use the input file's directory.
WORK_PARENT="${TMPDIR:-$(dirname "$(readlink -f "$IN")")}"
WORK="$(mktemp -d "$WORK_PARENT/.vmwork.XXXXXX")"; MNT="$WORK/mnt"; mkdir -p "$MNT"
cleanup(){ guestunmount "$MNT" 2>/dev/null || true; rm -rf "$WORK"; }
trap cleanup EXIT

# --- 1. get the source disk (OVA or bare image) + writable copy ------------
# Accept an .ova OR a standalone disk: VirtualBox .vdi, VMware .vmdk,
# Hyper-V .vhd/.vhdx, raw/.img, qcow2. qemu-img reads them all directly.
case "${IN,,}" in
  *.ova)
    echo ">> extracting OVA..."
    tar -xf "$IN" -C "$WORK"
    SRC_DISK="$(find_disk "$WORK")"
    [[ -n "$SRC_DISK" ]] || { echo "No disk image found inside OVA"; exit 1; } ;;
  *.vdi|*.vmdk|*.vhd|*.vhdx|*.img|*.raw|*.qcow2|*.hdd)
    SRC_DISK="$IN" ;;
  *)
    echo "Unsupported input: $IN"
    echo "Give an .ova or a disk image (.vdi .vmdk .vhd .vhdx .img .raw .qcow2)"; exit 1 ;;
esac
echo ">> source disk: $(basename "$SRC_DISK")  (format auto-detected)"
EDIT="$WORK/edit.qcow2"
echo ">> converting to writable image..."
qemu-img convert -p -O qcow2 "$SRC_DISK" "$EDIT"

# --- 2. clear Administrator password via chntpw on the SAM hive ------------
echo ">> mounting NTFS (rw) to edit SAM..."
guestmount -a "$EDIT" -i --rw "$MNT"

SAM="$(find "$MNT" -ipath '*/System32/config/SAM' | head -n1)"
[[ -n "$SAM" ]] || { echo "SAM hive not found — is this really a Windows disk?"; exit 1; }
echo ">> clearing + enabling built-in Administrator (RID 500)..."
# RID 0x1f4 (500) = built-in admin even if it was renamed.
# menu keys: 1=clear password, 2=unlock/enable, q=quit edit, y=write hive
#
# NOTE: chntpw returns a NON-ZERO exit code even when it succeeds, so we must
# NOT judge success by its exit status (the old `|| exit 1` aborted right after
# a good write). Instead we capture its output and check that it actually wrote
# the hive — chntpw prints "<SAM> - OK" on success, "... FAILED" on real failure.
CHNT_OUT="$(printf '1\n2\nq\ny\n' | chntpw -u 0x1f4 "$SAM" 2>&1)" || true
printf '%s\n' "$CHNT_OUT"
# chntpw's exit code is unreliable, AND its verbose output contains unrelated
# words like "Failed logins before lockout is: 0", so we must judge success ONLY
# by the hive-write result line: "<...SAM> - OK" on success (chntpw prints
# "<...SAM> - FAILED to write!" if the write itself fails).
if printf '%s' "$CHNT_OUT" | grep -qE '> - OK'; then
  echo ">> SAM hive written OK (Administrator password cleared + account enabled)"
else
  echo "chntpw did not write the SAM hive — aborting"; exit 1
fi

# --- 3. inject a first-boot task that sets Administrator's password ---------
# Done WHILE the filesystem is still mounted, by editing the SYSTEM and SOFTWARE
# hive files directly with hivexregedit (hivex). We deliberately avoid
# virt-win-reg: it needs the Sys::Guestfs perl binding, which is frequently
# missing/broken after a perl upgrade. Two mechanisms for robustness:
#   (a) a one-shot LocalSystem service under ControlSet001 (NOT CurrentControlSet,
#       which does not exist offline) -> runs before logon, sets+enables the
#       account, then deletes itself;
#   (b) a RunOnce under SOFTWARE as a fallback that runs at first interactive logon.
# chntpw already blanked the password, so Administrator can log in regardless.
echo ">> injecting first-boot task to set Administrator password to $NEWPW ..."
NET='C:\Windows\System32\net.exe'
CMDX='C:\Windows\System32\cmd.exe'
SCX='C:\Windows\System32\sc.exe'
SETCMD="$NET user Administrator $NEWPW & $NET user Administrator /active:yes"
SVCCMD="$CMDX /c $SETCMD & $SCX delete SetAdminPw"
RUNCMD="$CMDX /c $SETCMD"
reg_esc() { printf '%s' "$1" | sed 's/\\/\\\\/g'; }   # escape \ -> \\ for .reg values

REG_OK=0
edit_hive() { # $1=ipath-glob  $2=.reg-prefix  $3=reg-file
  local hive; hive="$(find "$MNT" -ipath "$1" | head -n1)"
  [[ -n "$hive" ]] || { echo "   ! hive not found: $1"; return 1; }
  cp "$hive" "$WORK/hive.tmp" || return 1
  if hivexregedit --merge --prefix "$2" "$WORK/hive.tmp" "$3"; then
    cp "$WORK/hive.tmp" "$hive" && { REG_OK=1; return 0; }
  fi
  echo "   ! failed to edit $(basename "$hive")"; return 1
}

SREG="$WORK/system.reg"
{ printf 'Windows Registry Editor Version 5.00\n\n'
  printf '[HKEY_LOCAL_MACHINE\\SYSTEM\\ControlSet001\\Services\\SetAdminPw]\n'
  printf '"Type"=dword:00000010\n"Start"=dword:00000002\n"ErrorControl"=dword:00000001\n'
  printf '"ImagePath"="%s"\n' "$(reg_esc "$SVCCMD")"
  printf '"ObjectName"="LocalSystem"\n"DisplayName"="SetAdminPw"\n'
} > "$SREG"
edit_hive '*/System32/config/SYSTEM' 'HKEY_LOCAL_MACHINE\SYSTEM' "$SREG" \
  && echo "   + service SetAdminPw added (ControlSet001)"

FREG="$WORK/software.reg"
{ printf 'Windows Registry Editor Version 5.00\n\n'
  printf '[HKEY_LOCAL_MACHINE\\SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\RunOnce]\n'
  printf '"SetAdminPw"="%s"\n' "$(reg_esc "$RUNCMD")"
} > "$FREG"
edit_hive '*/System32/config/SOFTWARE' 'HKEY_LOCAL_MACHINE\SOFTWARE' "$FREG" \
  && echo "   + RunOnce fallback added (SOFTWARE)"

[[ "$REG_OK" -eq 1 ]] || echo "   (no registry task injected — blank Administrator login still works)"

guestunmount "$MNT"; sleep 1

# --- 4. convert back + rebuild OVA -----------------------------------------
NEW_VMDK="$WORK/disk.vmdk"
echo ">> converting back to VMDK..."
qemu-img convert -p -O vmdk "$EDIT" "$NEW_VMDK"

OUTDIR="$(dirname "$IN")"; BASE="$(basename "$IN")"; BASE="${BASE%.*}"
OUT_OVA="$OUTDIR/${BASE}_1.ova"
VM="winreset-tmp-$$"
echo ">> building $VM and exporting OVA..."
VBoxManage createvm --name "$VM" --ostype Windows2019_64 --register >/dev/null
VBoxManage modifyvm "$VM" --memory 4096 --cpus 2 --firmware efi >/dev/null
VBoxManage storagectl "$VM" --name SATA --add sata --controller IntelAhci >/dev/null
VBoxManage storageattach "$VM" --storagectl SATA --port 0 --device 0 \
  --type hdd --medium "$NEW_VMDK" >/dev/null
rm -f "$OUT_OVA"
VBoxManage export "$VM" --output "$OUT_OVA" >/dev/null
VBoxManage unregistervm "$VM" --delete >/dev/null 2>&1 || true

echo
echo "DONE."
echo "New OVA : $OUT_OVA"
echo "Login   : Administrator  (password is BLANK — this always works)"
if [[ "$REG_OK" -eq 1 ]]; then
echo "          A first-boot task also sets the password to '$NEWPW'. If you log"
echo "          in during that first boot before it finishes, the password is"
echo "          briefly blank — just log in blank, or reboot once and use $NEWPW."
else
echo "          (First-boot password task was NOT injected — log in with a blank"
echo "           password, then set your own with: net user Administrator <pw>)"
fi
