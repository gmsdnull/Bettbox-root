#!/system/bin/sh
set -u
MODDIR=${1:?Bettbox module path required}
. "$MODDIR/scripts/common.sh"
[ "$(id -u)" = 0 ] || exit 1
for d in "$BASE" "$BASE/run" "$BASE/state" "$BASE/config" "$BASE/bin" "$BASE/logs"; do bbx_private_dir "$d" || exit 1; done
exec 9>"$BASE/run/supervisor.lock" || exit 1
if command -v flock >/dev/null 2>&1; then flock -n -x 0 <&9 || exit 0
elif [ -x /data/adb/ksu/bin/busybox ]; then /data/adb/ksu/bin/busybox flock -n -x 0 <&9 || exit 0
elif [ -x /data/adb/magisk/busybox ]; then /data/adb/magisk/busybox flock -n -x 0 <&9 || exit 0
else exit 1; fi

rm -f "$BASE/run/module-removed"
i=0
until [ "$(getprop sys.boot_completed)" = 1 ]; do
  bbx_enabled && [ "$i" -lt 90 ] || exit 0
  sleep 2; i=$((i+1))
done
bbx_enabled || exit 0
case "$(getprop ro.product.cpu.abi)" in
  x86_64) abi=x86_64 ;;
  arm64-v8a) abi=arm64-v8a ;;
  *) exit 1 ;;
esac
pidfile="$BASE/run/daemon.pid"
[ ! -f "$pidfile" ] || bbx_terminate "$(cat "$pidfile")"
bbx_cleanup || exit 1
bbx_copy "$MODDIR/bin/$abi/bettboxd" "$DAEMON" 0700 || exit 1
for name in GeoSite.dat geoip.metadb ASN.mmdb BundleMRS.7z GeoIP.dat; do
  [ ! -L "$BASE/$name" ] || exit 1
  if [ -e "$BASE/$name" ]; then
    [ -f "$BASE/$name" ] || exit 1
    continue
  fi
  [ ! -f "$MODDIR/geodata/$name" ] || bbx_copy "$MODDIR/geodata/$name" "$BASE/$name" 0600 || exit 1
done
bbx_copy "$MODDIR/scripts/bootstrap.sh" "$BASE/bootstrap.sh" 0700 || exit 1
child=''
log="$BASE/logs/daemon.log"

finish() {
  trap - HUP INT TERM
  bbx_terminate "$child"
  [ -z "$child" ] || wait "$child" 2>/dev/null
  bbx_cleanup
  rm -f "$pidfile"
}
trap 'finish; exit 0' HUP INT TERM

rotate_log() {
  bytes=$(stat -c %s "$log" 2>/dev/null) || return 0
  if [ "$bytes" -gt 1048576 ]; then
    if tail -c 524288 "$log" > "$log.prev.tmp"; then
      mv -f "$log.prev.tmp" "$log.prev"
      # The child holds an O_APPEND descriptor, so preserve the inode.
      : > "$log"
    fi
  fi
}

limit=4
attempt=0
delay=1
while bbx_enabled && [ "$attempt" -lt "$limit" ]; do
  attempt=$((attempt+1))
  started=$(date +%s)
  printf 'supervisor: launch %s of %s\n' "$attempt" "$limit" >> "$log"
  "$DAEMON" serve --data-dir "$BASE" --network-script "$MODDIR/scripts/network.sh" </dev/null >> "$log" 2>&1 9>&- &
  child=$!
  printf '%s\n' "$child" > "$pidfile.new" && mv -f "$pidfile.new" "$pidfile"
  while kill -0 "$child" 2>/dev/null; do
    if ! bbx_enabled; then finish; exit 0; fi
    rotate_log
    sleep 1
  done
  wait "$child"; rc=$?
  child=''
  rm -f "$pidfile"
  printf 'supervisor: daemon exit=%s, removing capture\n' "$rc" >> "$log"
  bbx_cleanup || exit 1
  if [ "$(($(date +%s)-started))" -ge 120 ]; then attempt=0; delay=1; fi
  if [ "$attempt" -lt "$limit" ]; then sleep "$delay"; delay=$((delay*2)); fi
done
if [ "$attempt" -ge "$limit" ]; then printf 'supervisor: exhausted crash budget (%s launches), capture removed\n' "$limit" >> "$log"; fi
rotate_log
