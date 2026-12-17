#!/system/bin/sh
# Only the chains, rule, table and mark below belong to this module.
set -u
umask 077
PATH=/system/bin:/system/xbin
export PATH
verb=${1:-}
base=${2:-/data/adb/bettbox}
case "$base" in /data/adb/bettbox|/data/adb/bettbox-*) ;; *) exit 2 ;; esac
[ "$(id -u)" = 0 ] && [ -d "$base/run" ] && [ ! -L "$base/run" ] || exit 2

OUT=BBX1_OUTPUT
IN=BBX1_INPUT
DNS=BBX1_DNS
PREF=9900
TABLE=17979
CAPTURE=0x20000000
BYPASS=0x40000000
TAG="$CAPTURE/$CAPTURE"
PORT=17981
APPS=10000-2147483647
TUNDEV=bbx0
owner="$base/run/network.owner"
boot=$(cat /proc/sys/kernel/random/boot_id) || exit 2
[ -n "$boot" ] || exit 2

sayerr() { printf '%s\n' "$*" >&2; }
die() { sayerr "$@"; exit 1; }

# tproxy: app traffic is marked and delivered to the local transparent sockets.
# tun:    the same mark sends app traffic into the daemon's TUN device instead.
mode=${3:-tproxy}
case "$mode" in tproxy|tun) ;; *) sayerr 'network mode must be tproxy or tun'; exit 2 ;; esac

# Private daemon-owned data, never shell code. Older daemons without this file
# retain the original all-apps/private-bypass policy. 'down' must always work,
# even when a policy is missing, corrupt, or has been replaced by a symlink.
load_policy() {
  policy_access=all; policy_private=1; policy_shared_dns=capture; policy_uids=''
  policy="$base/state/network-policy"
  [ ! -L "$base/state" ] && [ ! -L "$policy" ] || return 1
  [ -e "$policy" ] || return 0
  [ -d "$base/state" ] && [ -f "$policy" ] || return 1
  [ "$(stat -c '%u:%a' "$base/state" 2>/dev/null)" = 0:700 ] || return 1
  case "$(stat -c '%u:%a' "$policy" 2>/dev/null)" in 0:600|0:400) ;; *) return 1 ;; esac
  [ "$(wc -c < "$policy")" -le 65536 ] || return 1
  seen_version=0; seen_access=0; seen_private=0; seen_dns=0; uid_count=0
  while IFS=' ' read -r key value extra || [ -n "$key$value$extra" ]; do
    [ -z "$extra" ] && [ -n "$value" ] || return 1
    case "$key" in
      version) [ "$seen_version" = 0 ] && [ "$value" = 1 ] || return 1; seen_version=1 ;;
      access)
        [ "$seen_access" = 0 ] || return 1
        case "$value" in all|allow|deny) policy_access=$value ;; *) return 1 ;; esac
        seen_access=1 ;;
      bypass-private)
        [ "$seen_private" = 0 ] || return 1
        case "$value" in 0|1) policy_private=$value ;; *) return 1 ;; esac
        seen_private=1 ;;
      shared-dns)
        [ "$seen_dns" = 0 ] || return 1
        case "$value" in capture|bypass) policy_shared_dns=$value ;; *) return 1 ;; esac
        seen_dns=1 ;;
      uid)
        case "$value" in ''|0*|*[!0-9]*) return 1 ;; esac
        [ "${#value}" -le 10 ] && [ "$value" -le 2147483647 ] && [ "$value" != 1051 ] || return 1
        case " $policy_uids " in *" $value "*) return 1 ;; esac
        uid_count=$((uid_count+1)); [ "$uid_count" -le 4096 ] || return 1
        policy_uids="${policy_uids}${policy_uids:+ }$value" ;;
      *) return 1 ;;
    esac
  done < "$policy"
  [ "$seen_version$seen_access$seen_private$seen_dns" = 1111 ] || return 1
  if [ "$policy_access" = all ]; then
    [ -z "$policy_uids" ] && [ "$policy_shared_dns" = capture ] || return 1
  else
    # Shared root/netd DNS cannot be mapped back to the originating app. In
    # per-app mode leave it direct rather than intercept excluded apps' DNS.
    [ "$policy_shared_dns" = bypass ] || return 1
  fi
}
if [ "$verb" != down ]; then
  load_policy || { sayerr 'invalid or unsafe Root network policy; refusing capture'; exit 2; }
fi

if command -v flock >/dev/null 2>&1; then
  locker=flock
elif [ -x /data/adb/ksu/bin/busybox ]; then
  locker=/data/adb/ksu/bin/busybox
elif [ -x /data/adb/magisk/busybox ]; then
  locker=/data/adb/magisk/busybox
else
  die 'flock unavailable; refusing to modify firewall'
fi
exec 8>"$base/run/network.lock" || exit 2
acquire_lock() {
  if [ "$locker" = flock ]; then flock -n -x 0 <&8
  else "$locker" flock -n -x 0 <&8; fi
}
tries=0
until acquire_lock; do
  [ "$tries" -lt 3 ] || die 'network operation busy'
  tries=$((tries+1)); sleep 1
done

select_family() {
  family=$1
  if [ "$family" = 4 ]; then
    tool=iptables; loop=127.0.0.1; default=0.0.0.0/0; loopnet=127.0.0.0/8
    excluded='0.0.0.0/8 224.0.0.0/4 240.0.0.0/4'
    reserved='10.0.0.0/8 100.64.0.0/10 169.254.0.0/16 172.16.0.0/12 192.168.0.0/16'
  else
    tool=ip6tables; loop=::1; default=::/0; loopnet=::1/128
    excluded='::/128 ::ffff:0:0/96 ff00::/8'
    reserved='fc00::/7 fe80::/10'
  fi
}
xt() { "$tool" -w 1 "$@"; }
legacy_nat_available() { xt -t nat -S >/dev/null 2>&1; }
ipt() { ip "-$family" "$@"; }
owned() { [ -f "$owner" ] && [ "$(cat "$owner")" = "$boot" ]; }

# A stale marker can survive a reboot, when kernel routing state is already
# gone. Do not treat a mismatched marker as proof of ownership: first ensure
# none of this script's uniquely named capture chains, policy rules, or routes
# remain. A failed probe is ambiguous and must keep cleanup fail-closed.
network_artifacts_present() {
  for f in 4 6; do
    select_family "$f"
    rules=$(xt -t mangle -S) || return 2
    case "$rules" in *BBX1_OUTPUT*|*BBX1_INPUT*|*BBX1_DNS*) return 0 ;; esac
    if legacy_nat_available; then
      rules=$(xt -t nat -S) || return 2
      case "$rules" in *BBX1_DNS*) return 0 ;; esac
    fi
    policy_entries=$(ipt rule show) || return 2
    if printf '%s\n' "$policy_entries" | grep -Eq "^$PREF:.*fwmark $TAG.*lookup $TABLE( |$)"; then
      return 0
    fi
    # Querying one nonexistent table fails on some Android/iproute2 builds.
    # The all-tables query is valid after reboot and includes table numbers.
    routes=$(ipt route show table all) || return 2
    if printf '%s\n' "$routes" | grep -Eq "(^| )table $TABLE( |$)"; then
      return 0
    fi
  done
  return 1
}

check_vpn() {
  for f in 4 6; do
    select_family "$f"
    rules=$(ipt rule show) || { sayerr "cannot inspect IPv$family policy rules"; return 1; }
    if printf '%s\n' "$rules" | grep -Eq 'lookup (tun|tap)[0-9]'; then
      sayerr 'an Android VPN is active; stop it before using Bettbox Root'; return 1
    fi
  done
  [ "$(settings get global private_dns_mode 2>/dev/null)" != hostname ] || {
    sayerr 'strict Private DNS is active; choose Automatic or Off before starting Bettbox Root'; return 1
  }
}

tun_up() {
  ip link show "$TUNDEV" >/dev/null 2>&1 || return 1
  ip link show "$TUNDEV" | head -n 1 | grep -q 'UP'
}

conflicts() {
  rules=$(ipt rule show) || return 1
  if printf '%s\n' "$rules" | grep -Eq "^$PREF:|lookup $TABLE( |$)"; then
    sayerr "IPv$family priority $PREF/table $TABLE already in use"; return 1
  fi
  # netd uses the low fwmark fields. Refuse any existing policy masks that
  # would interpret our bits; don't alter the existing rule or vendor mark.
  for field in $(printf '%s\n' "$rules" | awk '{for(i=1;i<NF;i++) if($i=="fwmark") print $(i+1)}'); do
    field=${field#*/}
    case "$field" in 0x*) ;; *) sayerr 'unknown Android fwmark format'; return 1 ;; esac
    if [ $((field & (CAPTURE | BYPASS))) -ne 0 ]; then
      sayerr "IPv$family Android policy mark conflicts with Bettbox"; return 1
    fi
  done
  routes=$(ipt route show table "$TABLE" 2>/dev/null) || routes=''
  [ -z "$routes" ] || { sayerr "IPv$family route table $TABLE is not empty"; return 1; }
  xt -t mangle -S >/dev/null || return 1
  if xt -t mangle -S "$OUT" >/dev/null 2>&1 || xt -t mangle -S "$IN" >/dev/null 2>&1 || xt -t mangle -S "$DNS" >/dev/null 2>&1; then
    sayerr "IPv$family Bettbox chain names already exist without ownership"; return 1
  fi
  if legacy_nat_available && xt -t nat -S "$DNS" >/dev/null 2>&1; then
    sayerr "IPv$family legacy Bettbox DNS chain exists without ownership"; return 1
  fi
  if [ "$mode" = tun ]; then
    tun_up || { sayerr "TUN device $TUNDEV is missing or down"; return 1; }
  fi
}

# Generate and verify exactly the same rules. Counting rules as well as using
# -C detects obsolete policy rules after a policy update or a partial repair.
policy_rule() {
  rule_table=$1; rule_chain=$2; shift 2
  case "$rule_table:$rule_chain" in
    mangle:$OUT) out_rules=$((out_rules+1)) ;;
    mangle:$DNS) dns_rules=$((dns_rules+1)) ;;
    mangle:$IN) in_rules=$((in_rules+1)) ;;
  esac
  xt -t "$rule_table" "-$rule_action" "$rule_chain" "$@"
}

policy_rules() {
  rule_action=$1; out_rules=0; dns_rules=0; in_rules=0
  policy_rule mangle "$OUT" -m mark --mark "$BYPASS/$BYPASS" -j RETURN &&
  policy_rule mangle "$OUT" -o lo -j RETURN &&
  policy_rule mangle "$DNS" -m mark --mark "$BYPASS/$BYPASS" -j RETURN &&
  policy_rule mangle "$DNS" -d "$loopnet" -j RETURN || return 1
  for cidr in $excluded; do
    policy_rule mangle "$OUT" -d "$cidr" -j RETURN &&
    policy_rule mangle "$DNS" -d "$cidr" -j RETURN || return 1
  done
  # Classify DNS before the private-network bypass, so LAN resolvers are
  # captured too. The transparent/TUN ingress serves DNS without NAT.
  policy_rule mangle "$OUT" -j "$DNS" || return 1
  if [ "$policy_private" = 1 ]; then
    # Bypass ordinary LAN traffic, but still capture port 53 to the LAN DNS
    # supplied by Android (routers and emulators commonly use private IPs).
    for cidr in $reserved; do
      policy_rule mangle "$OUT" -d "$cidr" -j RETURN || return 1
    done
  fi
  if [ "$policy_access" = deny ]; then
    for uid in $policy_uids; do
      policy_rule mangle "$OUT" -m owner --uid-owner "$uid" -j RETURN &&
      policy_rule mangle "$DNS" -m owner --uid-owner "$uid" -j RETURN || return 1
    done
  fi
  targets=$APPS
  if [ "$policy_access" = allow ]; then targets=$policy_uids; fi
  for p in tcp udp; do
    # The DNS chain has already decided whether this UID should be captured.
    policy_rule mangle "$OUT" -p "$p" --dport 53 -j RETURN || return 1
    for uid in $targets; do
      policy_rule mangle "$OUT" -p "$p" -m owner --uid-owner "$uid" -j MARK --set-xmark "$TAG" &&
      policy_rule mangle "$DNS" -p "$p" --dport 53 -m owner --uid-owner "$uid" -j MARK --set-xmark "$TAG" || return 1
    done
    if [ "$policy_shared_dns" = capture ]; then
      for uid in 0 1051; do
        policy_rule mangle "$DNS" -p "$p" --dport 53 -m owner --uid-owner "$uid" -j MARK --set-xmark "$TAG" || return 1
      done
    fi
    if [ "$mode" = tproxy ]; then
      policy_rule mangle "$IN" -p "$p" -j TPROXY --on-ip "$loop" --on-port "$PORT" --tproxy-mark "$TAG" || return 1
    fi
  done
}

chain_count() { xt -t "$1" -S "$2" | awk '$1 == "-A" {n++} END {print n+0}'; }

# A jump that exists below a terminal vendor rule does not acquire traffic.
# Reinstall our jump at the head without changing any unrelated parent rules.
verify_first_jump() {
  parent_table=$1; parent_chain=$2; shift 2
  parent_rules=$(xt -t "$parent_table" -S "$parent_chain") || return 1
  printf '%s\n' "$parent_rules" | awk -v expected="-A $parent_chain $*" '
    $1 == "-A" { if (++n == 1) first=$0; if ($0 == expected) hits++ }
    END { exit !(first == expected && hits == 1) }'
}

status_one() {
  verify_first_jump mangle OUTPUT -j "$OUT" || return 1
  policy_rules C || return 1
  [ "$(chain_count mangle "$OUT")" = "$out_rules" ] &&
  [ "$(chain_count mangle "$DNS")" = "$dns_rules" ] || return 1
  if [ "$mode" = tproxy ]; then
    [ "$(chain_count mangle "$IN")" = "$in_rules" ] || return 1
    verify_first_jump mangle PREROUTING -i lo -m mark --mark "$TAG" -j "$IN" || return 1
    ipt route show table "$TABLE" | grep -Eq '^local (default|0\.0\.0\.0/0|::/0) dev lo( |$)' || return 1
  else
    tun_up || return 1
    ipt route show table "$TABLE" | grep -Eq "^default dev $TUNDEV( |$)" || return 1
  fi
  policy_entries=$(ipt rule show) || return 1
  [ "$(printf '%s\n' "$policy_entries" | grep -Ec "^$PREF:.*fwmark $TAG.*lookup $TABLE( |$)")" = 1 ]
}

status_all() {
  owned || return 1
  for f in 4 6; do select_family "$f"; status_one >/dev/null 2>&1 || return 1; done
}

remove_jump() {
  table=$1; chain=$2; shift 2
  rounds=0
  while xt -t "$table" -C "$chain" "$@" >/dev/null 2>&1; do
    [ "$rounds" -lt 8 ] && xt -t "$table" -D "$chain" "$@" || return 1
    rounds=$((rounds+1))
  done
}

remove_policy_rules() {
  rule_rounds=0
  while :; do
    policy_entries=$(ipt rule show) || return 1
    printf '%s\n' "$policy_entries" | grep -Eq "^$PREF:.*fwmark $TAG.*lookup $TABLE( |$)" || return 0
    [ "$rule_rounds" -lt 8 ] && ipt rule del pref "$PREF" fwmark "$TAG" lookup "$TABLE" || return 1
    rule_rounds=$((rule_rounds+1))
  done
}

remove_chain() {
  if xt -t "$1" -S "$2" >/dev/null 2>&1; then
    xt -t "$1" -F "$2" && xt -t "$1" -X "$2" || return 1
  fi
}

cleanup_one() {
  result=0
  # Detach OUTPUT first; even if a later delete fails, new traffic goes direct.
  xt -t mangle -S >/dev/null || return 1
  remove_jump mangle OUTPUT -j "$OUT" || result=1
  remove_jump mangle OUTPUT -j "$DNS" || result=1
  # Upgrade cleanup only: NAT is no longer required, but drain old owned
  # REDIRECT rules on kernels that still provide that table.
  nat_present=0
  if legacy_nat_available; then
    nat_present=1
    remove_jump nat OUTPUT -j "$DNS" || result=1
  fi
  remove_jump mangle PREROUTING -i lo -m mark --mark "$TAG" -j "$IN" || result=1
  remove_policy_rules || result=1
  # Either strategy may have been installed by an earlier run; drain both.
  if ipt route show table "$TABLE" 2>/dev/null | grep -Eq '^local (default|0\.0\.0\.0/0|::/0) dev lo( |$)'; then
    ipt route del local "$default" dev lo table "$TABLE" || result=1
  fi
  rounds=0
  while ipt route show table "$TABLE" 2>/dev/null | grep -Eq "^default dev $TUNDEV( |$)"; do
    [ "$rounds" -lt 4 ] && ipt route del default dev "$TUNDEV" table "$TABLE" || { result=1; break; }
    rounds=$((rounds+1))
  done
  remove_chain mangle "$OUT" || result=1
  remove_chain mangle "$IN" || result=1
  remove_chain mangle "$DNS" || result=1
  if [ "$nat_present" = 1 ]; then remove_chain nat "$DNS" || result=1; fi
  return "$result"
}

cleanup_all() {
  if ! owned; then
    network_artifacts_present
    artifact_state=$?
    case "$artifact_state" in
      0) sayerr 'Bettbox network ownership is unverified while capture state remains'; return 1 ;;
      1) [ ! -e "$owner" ] || rm -f "$owner" || return 1 ;;
      *) sayerr 'cannot verify Bettbox network state without its owner marker'; return 1 ;;
    esac
    return 0
  fi
  ok=0
  for f in 4 6; do select_family "$f"; cleanup_one || ok=1; done
  if [ "$ok" = 0 ]; then rm -f "$owner"; else sayerr 'Bettbox network cleanup incomplete'; fi
  return "$ok"
}

prepare_one() {
  xt -t mangle -N "$OUT" || return 1
  if [ "$mode" = tproxy ]; then xt -t mangle -N "$IN" || return 1; fi
  xt -t mangle -N "$DNS" || return 1
  policy_rules A || return 1
  if [ "$mode" = tproxy ]; then
    ipt route add local "$default" dev lo table "$TABLE" &&
    xt -t mangle -I PREROUTING 1 -i lo -m mark --mark "$TAG" -j "$IN" || return 1
  else
    ipt route add default dev "$TUNDEV" table "$TABLE" || return 1
  fi
  ipt rule add pref "$PREF" fwmark "$TAG" lookup "$TABLE"
}

install_all() {
  for f in 4 6; do select_family "$f"; prepare_one || return 1; done
  for f in 4 6; do
    select_family "$f"
    xt -t mangle -I OUTPUT 1 -j "$OUT" || return 1
  done
  status_all
}

case "$verb" in
  down) cleanup_all ;;
  status) check_vpn && status_all ;;
  up)
    check_vpn || exit 1
    if status_all; then exit 0; fi
    cleanup_all || exit 1
    for f in 4 6; do select_family "$f"; conflicts || exit 1; done
    printf '%s\n' "$boot" > "$owner.new" && mv -f "$owner.new" "$owner" || die 'cannot record firewall ownership'
    trap 'cleanup_all; exit 1' HUP INT TERM
    if ! install_all; then cleanup_all; die "$mode capture installation or verification failed; attempted rollback"; fi
    trap - HUP INT TERM
    ;;
  *) die 'usage: network.sh up|down|status [base] [tproxy|tun]' ;;
esac
