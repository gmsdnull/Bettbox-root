#!/system/bin/sh
MODDIR=${0%/*}
. "$MODDIR/scripts/common.sh"
if ! bbx_enabled || [ ! -x "$DAEMON" ]; then
  echo 'Bettbox module disabled or awaiting reboot.'
  exit 1
fi
state=$("$DAEMON" ctl --data-dir "$BASE" status </dev/null) || {
  echo 'Bettbox daemon is offline. See /data/adb/bettbox/logs/daemon.log.'
  exit 1
}
if printf '%s\n' "$state" | grep -q '"desiredRunning":true'; then verb=stop; else verb=start; fi
exec "$DAEMON" ctl --data-dir "$BASE" "$verb" </dev/null
