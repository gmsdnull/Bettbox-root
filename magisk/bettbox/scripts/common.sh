# Sourced by Bettbox lifecycle scripts. Never reads App-controlled paths.
umask 077
PATH=/system/bin:/system/xbin
export PATH
unset SKIP_SAFE_PATH_CHECK SAFE_PATHS HTTP_PROXY HTTPS_PROXY ALL_PROXY http_proxy https_proxy all_proxy
BASE=/data/adb/bettbox
DAEMON="$BASE/bin/bettboxd"

bbx_private_dir() {
  [ ! -L "$1" ] || return 1
  mkdir -p "$1" && [ -d "$1" ] && chown 0:0 "$1" && chmod 0700 "$1"
}

bbx_copy() {
  from=$1; to=$2; mode=$3
  [ -f "$from" ] && [ ! -L "$from" ] || return 1
  if [ ! -L "$to" ] && [ -f "$to" ] && cmp -s "$from" "$to"; then
    chmod "$mode" "$to"
    return
  fi
  tmp=$(mktemp "${to%/*}/.bettbox.XXXXXX") || return 1
  if ! cat "$from" > "$tmp" || ! chmod "$mode" "$tmp" || ! mv -f "$tmp" "$to"; then
    rm -f "$tmp"
    return 1
  fi
}

bbx_running() {
  case "$1" in ''|*[!0-9]*) return 1 ;; esac
  [ "$1" -gt 1 ] || return 1
  exe=$(readlink "/proc/$1/exe") || return 1
  [ "$exe" = "$DAEMON" ] || [ "$exe" = "$DAEMON (deleted)" ]
}

bbx_terminate() {
  pid=$1
  bbx_running "$pid" || return 0
  kill -TERM "$pid" 2>/dev/null || return 0
  i=0
  while bbx_running "$pid" && [ "$i" -lt 8 ]; do sleep 1; i=$((i+1)); done
  if bbx_running "$pid"; then kill -KILL "$pid" 2>/dev/null || return 1; fi
}

bbx_cleanup() {
  n=0
  while [ "$n" -lt 3 ]; do
    /system/bin/sh "$MODDIR/scripts/network.sh" down "$BASE" && return 0
    n=$((n+1)); sleep 1
  done
  return 1
}

bbx_enabled() {
  [ -d "$MODDIR" ] && [ ! -e "$MODDIR/disable" ] && [ ! -e "$MODDIR/remove" ] && [ ! -e "$BASE/run/module-removed" ]
}
