#!/system/bin/sh
# Magisk late_start service. The supervisor waits for Android's boot flag.
MODDIR=${0%/*}
[ ! -e "$MODDIR/disable" ] && [ ! -e "$MODDIR/remove" ] || exit 0
exec /system/bin/sh "$MODDIR/scripts/supervisor.sh" "$MODDIR"
