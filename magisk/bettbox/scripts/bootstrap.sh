#!/system/bin/sh
# This is the only root bootstrap command called by the App.
set -u
umask 077
PATH=/system/bin:/system/xbin
export PATH
[ "$(id -u)" = 0 ] || exit 126
[ "$#" = 1 ] || exit 2
base=/data/adb/bettbox
bin="$base/bin/bettboxd"
[ -x "$bin" ] || exit 127
case "$1" in
  pair|rotate) exec "$bin" "$1" --data-dir "$base" ;;
  *) exit 2 ;;
esac
