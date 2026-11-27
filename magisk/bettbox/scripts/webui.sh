#!/system/bin/sh
set -eu
export PATH=/system/bin:/system/xbin
[ "$(id -u)" = 0 ] || exit 1
base=/data/adb/bettbox
bin=$base/bin/bettboxd
download=/storage/emulated/0/Download
ctl() { "$bin" ctl "$@"; }
case "${1:-}" in
  status|start|stop)
    [ "$#" = 1 ] || exit 2
    ctl "$1" </dev/null
    ;;
  tun|tproxy)
    [ "$#" = 1 ] || exit 2
    printf '"%s"' "$1" | ctl setNetwork
    ;;
  files)
    [ "$#" = 1 ] || exit 2
    for path in "$download"/*; do
      [ -f "$path" ] && [ ! -L "$path" ] || continue
      case "$path" in *.[yY][mM][lL]|*.[yY][aA][mM][lL]) ;; *) continue ;; esac
      printf '%s' "${path##*/}" | base64 | tr -d '\r\n'
      printf '\n'
    done
    ;;
  import)
    [ "$#" = 2 ] || exit 2
    [ "${#2}" -le 344 ] || exit 2
    case "$2" in ''|*[!A-Za-z0-9+/=]*) exit 2 ;; esac
    name=$(printf '%s' "$2" | base64 -d) || exit 2
    case "$name" in */*|.*) exit 2 ;; *.[yY][mM][lL]|*.[yY][aA][mM][lL]) ;; *) exit 2 ;; esac
    path=$download/$name
    [ -f "$path" ] && [ ! -L "$path" ] || exit 2
    "$bin" import "$path"
    ;;
  *) exit 2 ;;
esac
