#!/system/bin/sh
MODDIR=${0%/*}
. "$MODDIR/scripts/common.sh"
[ -d "$BASE/run" ] && [ ! -L "$BASE/run" ] || exit 0
: > "$BASE/run/module-removed"
if [ -f "$BASE/run/daemon.pid" ]; then bbx_terminate "$(cat "$BASE/run/daemon.pid")"; fi
bbx_cleanup || echo 'Bettbox cleanup incomplete; reboot to discard all kernel state.' >&2
# Revoke pairing and retain user data for an explicit backup/reinstall.
rm -f "$BASE/run/daemon.pid" "$BASE/bootstrap.sh" "$DAEMON" "$BASE/state/token"
echo 'Bettbox configurations are retained under /data/adb/bettbox (root-only).'
