# Test-only in-process netfilter/IP model. Production functions and main case
# come from network.sh; no host firewall or privileged paths are touched.
xt() {
  printf '%s %s\n' "$family" "$*" >> "$base/trace"
  [ "$1" = -t ] || return 2
  fake_table=$2; fake_action=$3; shift 3
  if [ "$fake_table" = nat ]; then
    case "${BBX_FAKE_NAT:-none}:$family" in all:*|4:4) ;; *) return 1 ;; esac
  fi
  fake_chain=${1:-}; [ "$#" = 0 ] || shift
  fake_file="$base/mock/$family.$fake_table.$fake_chain"
  if [ "$fake_action" = -I ] && [ "${1:-}" = 1 ]; then shift; fi
  if [ "${BBX_FAKE_FAIL:-0}" = 1 ] && [ "$family" = 6 ] && [ "$fake_action" = -A ] && [ "$fake_chain" = BBX1_DNS ]; then
    case "$*" in *'-p udp'*) return 1 ;; esac
  fi
  case "$fake_action" in
    -N) [ ! -e "$fake_file" ] || return 1; : > "$fake_file" ;;
    -S)
      if [ -n "$fake_chain" ]; then
        [ -f "$fake_file" ] || return 1
        printf '%s\n' "-N $fake_chain"
        sed "s/^/-A $fake_chain /" "$fake_file"
      else
        for fake_entry in "$base/mock/$family.$fake_table."*; do
          [ -f "$fake_entry" ] || continue
          fake_name=${fake_entry##*.}
          printf '%s\n' "-N $fake_name"
          sed "s/^/-A $fake_name /" "$fake_entry"
        done
      fi
      ;;
    -C) [ -f "$fake_file" ] && grep -Fqx -- "$*" "$fake_file" ;;
    -A|-I)
      [ -f "$fake_file" ] || return 1
      if [ "$fake_action" = -I ]; then
        { printf '%s\n' "$*"; cat "$fake_file"; } > "$fake_file.tmp"
        mv "$fake_file.tmp" "$fake_file"
      else printf '%s\n' "$*" >> "$fake_file"; fi
      ;;
    -D)
      [ -f "$fake_file" ] && grep -Fqx -- "$*" "$fake_file" || return 1
      awk -v target="$*" '!removed && $0 == target {removed=1; next} {print}' "$fake_file" > "$fake_file.tmp"
      mv "$fake_file.tmp" "$fake_file"
      ;;
    -F) [ -f "$fake_file" ] || return 1; : > "$fake_file" ;;
    -X)
      [ -f "$fake_file" ] && [ ! -s "$fake_file" ] || return 1
      if grep -Fq -- "-j $fake_chain" "$base/mock/$family.$fake_table."*; then return 1; fi
      rm "$fake_file"
      ;;
    *) return 2 ;;
  esac
}
ipt() {
  fake_ip_kind=$1; fake_ip_action=$2; shift 2
  fake_ip_file="$base/mock/$family.$fake_ip_kind"
  case "$fake_ip_kind:$fake_ip_action" in
    rule:show) [ ! -f "$fake_ip_file" ] || cat "$fake_ip_file" ;;
    route:show)
      [ -f "$fake_ip_file" ] || return 0
      if [ "${2:-}" = all ]; then sed "s/$/ table $TABLE/" "$fake_ip_file"
      else cat "$fake_ip_file"; fi
      ;;
    rule:add) printf '%s\n' "$PREF: from all fwmark $TAG lookup $TABLE" >> "$fake_ip_file" ;;
    rule:del)
      fake_rule="$PREF: from all fwmark $TAG lookup $TABLE"
      [ -f "$fake_ip_file" ] && grep -Fqx -- "$fake_rule" "$fake_ip_file" || return 1
      awk -v target="$fake_rule" '!removed && $0 == target {removed=1; next} {print}' "$fake_ip_file" > "$fake_ip_file.tmp"
      mv "$fake_ip_file.tmp" "$fake_ip_file"
      ;;
    route:del) : > "$fake_ip_file" ;;
    route:add)
      if [ "$1" = local ]; then printf '%s\n' 'local default dev lo' > "$fake_ip_file"
      else printf '%s\n' "default dev $TUNDEV" > "$fake_ip_file"; fi
      ;;
    *) return 2 ;;
  esac
}
tun_up() { return 0; }
mkdir -p "$base/mock" "$base/run"
for fake_family in 4 6; do
  for fake_table_init in mangle nat; do
    for fake_builtin in OUTPUT PREROUTING; do
      fake_builtin_file="$base/mock/$fake_family.$fake_table_init.$fake_builtin"
      [ -f "$fake_builtin_file" ] || : > "$fake_builtin_file"
    done
  done
 done
