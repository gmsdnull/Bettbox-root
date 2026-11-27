# Sourced by the module manager after extracting the ZIP.
if [ "${KSU:-false}" = true ]; then
  ui_print '- Installing under KernelSU'
else
  [ "${MAGISK_VER_CODE:-0}" -ge 26000 ] || abort 'Bettbox requires Magisk v26.0+ or KernelSU'
fi
[ "${API:-0}" -ge 24 ] || abort 'Bettbox requires Android API 24 or later'
case "${ARCH:-}" in
  x64) abi=x86_64 ;;
  arm64) abi=arm64-v8a ;;
  *) abort 'Bettbox supports native x86_64 and arm64-v8a only' ;;
esac
[ -f "$MODPATH/bin/$abi/bettboxd" ] || abort "Missing native daemon for $abi"
(cd "$MODPATH" && sha256sum -c files.sha256 >/dev/null) || abort 'Bettbox ZIP checksum mismatch'
# service.sh needs space for the native executable, immutable rule data and
# the first staged configuration in the separate /data/adb/bettbox directory.
size=$(du -sk "$MODPATH/geodata" "$MODPATH/bin/$abi" | awk '{s+=$1} END{print s+16384}')
free=$(df -Pk /data/adb | awk 'END{print $4}')
[ -n "$free" ] && [ "$free" -ge "$size" ] || abort 'Insufficient free space for Bettbox data'
set_perm_recursive "$MODPATH" 0 0 0755 0644
set_perm "$MODPATH/bin/$abi/bettboxd" 0 0 0700
for f in "$MODPATH"/*.sh "$MODPATH"/scripts/*.sh; do set_perm "$f" 0 0 0755; done
version=$("$MODPATH/bin/$abi/bettboxd" --version) || abort 'Android failed to run the native daemon'
printf '%s' "$version" | grep -q "\"abi\":\"$abi\"" || abort 'Native daemon ABI mismatch'
ui_print '- Bettbox Root installs no boot image modifications or policy changes.'
ui_print '- Reboot, then import your Mihomo YAML with bettboxd from a root shell.'
ui_print '- The Bettbox app is optional.'
