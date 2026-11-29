#!/usr/bin/env bash
#
# reset-vm-root.sh — reset root password inside an OVA and rebuild the OVA
#
# Input:  vm.ova   -->   Output: vm_1.ova  (root password set to pass123)
#
# Requires: libguestfs-tools, qemu-utils, virtualbox (VBoxManage)
# Edits a copy — your original .ova is left untouched.
#
# Usage:
#   ./reset-vm-root.sh <image.ova> [newpassword]
#   (password defaults to pass123 if not given)

set -euo pipefail

IN="${1:?Usage: $0 <image.ova> [newpassword]}"
NEWPW="${2:-pass123}"

command -v qemu-img    >/dev/null || { echo "Missing qemu-img (install qemu-utils)"; exit 1; }
command -v virt-customize >/dev/null || { echo "Missing virt-customize (install libguestfs-tools)"; exit 1; }
command -v VBoxManage   >/dev/null || { echo "Missing VBoxManage (install virtualbox)"; exit 1; }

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
# /tmp is usually tmpfs (RAM-backed); extracting/converting multi-GB disk images
# there exhausts memory and fails with "No space left on device". Honour an
# explicit TMPDIR if the user set one, otherwise use the input file's directory.
WORK_PARENT="${TMPDIR:-$(dirname "$(readlink -f "$IN")")}"
WORK="$(mktemp -d "$WORK_PARENT/.vmwork.XXXXXX")"
trap 'rm -rf "$WORK"' EXIT
echo ">> working dir: $WORK"

# --- 1. Get the source disk: from an OVA, or a bare disk image -------------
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

# --- 2. Convert to a writable image, reset password ------------------------
EDIT="$WORK/edit.qcow2"
echo ">> converting to writable image..."
qemu-img convert -p -O qcow2 "$SRC_DISK" "$EDIT"

echo ">> setting root password..."
virt-customize -a "$EDIT" --root-password "password:$NEWPW"
# make sure root isn't locked or expired, so the new password actually works
virt-customize -a "$EDIT" \
  --run-command 'passwd -u root 2>/dev/null || true' \
  --run-command 'chage -M -1 -E -1 root 2>/dev/null || true' || true

# --- 3. Convert back to VMDK -----------------------------------------------
NEW_VMDK="$WORK/disk.vmdk"
echo ">> converting back to VMDK..."
qemu-img convert -p -O vmdk "$EDIT" "$NEW_VMDK"

# --- 4. Rebuild the OVA with VirtualBox ------------------------------------
OUTDIR="$(dirname "$IN")"
BASE="$(basename "${IN%.ova}")"
OUT_OVA="$OUTDIR/${BASE}_1.ova"

VM="reset-tmp-$$"
echo ">> building $VM and exporting OVA..."
VBoxManage createvm --name "$VM" --ostype Linux_64 --register >/dev/null
VBoxManage modifyvm "$VM" --memory 2048 --cpus 2 >/dev/null
VBoxManage storagectl "$VM" --name SATA --add sata --controller IntelAhci >/dev/null
VBoxManage storageattach "$VM" --storagectl SATA --port 0 --device 0 \
  --type hdd --medium "$NEW_VMDK" >/dev/null

rm -f "$OUT_OVA"
VBoxManage export "$VM" --output "$OUT_OVA" >/dev/null

# clean up the temporary VM (and its copy of the disk)
VBoxManage unregistervm "$VM" --delete >/dev/null 2>&1 || true

echo
echo "DONE."
echo "New OVA : $OUT_OVA"
echo "Login   : root / $NEWPW"
