#!/bin/bash
# Run from a trusted release. One backend unit per host.
set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
umask 022
die(){ echo "JPlag: $*" >&2; exit 1; }
[[ $EUID == 0 ]] || die "use sudo"
action=${1:-check}
unit=${2:-hnieoj.service}
[[ $unit =~ ^[A-Za-z0-9_][A-Za-z0-9_.-]*\.service$ ]] || die "invalid unit"
src=$(cd "$(dirname "$0")" && pwd -P)
dir=/usr/libexec/hnieoj/jplag
profile=/etc/apparmor.d/hnieoj-jplag-bwrap
drop=/etc/systemd/system/$unit.d/50-hnieoj-jplag.conf
group=hnieoj-jplag
state=/var/lib/hnieoj-jplag
exec 9>/run/hnieoj-jplag.lock
flock -n 9 || die "installer busy"
files=("$dir/bwrap" "$dir/limits.sh" "$profile" "$drop" "$dir/unit")
for f in "${files[@]}" "$state"; do
 [[ $(realpath -m "$f") == "$f" && ! -L $f ]] || die "unexpected link $f"
 p=$(dirname "$f")
 while [[ $p != / ]]; do
  if [[ -e $p ]]; then
   [[ $(stat -c %u "$p") == 0 ]] && (( (8#$(stat -c %a "$p") & 022) == 0 )) || die "untrusted directory $p"
  fi
  p=$(dirname "$p")
 done
done
if [[ -f $dir/unit ]]; then
 [[ $(cat "$dir/unit") == "$unit" ]] || die "already assigned to another service"
else
 for f in "${files[@]}"; do [[ ! -e $f ]] || die "unmanaged $f"; done
fi

preflight(){
 [[ $(dpkg --print-architecture) == amd64 && -f /sys/fs/cgroup/cgroup.controllers ]] || die "need amd64 and cgroup v2"
 [[ $(cat /proc/sys/kernel/apparmor_restrict_unprivileged_userns) == 1 ]] || die "userns restriction required"
 systemctl is-active --quiet apparmor || die "AppArmor inactive"
 [[ -f /etc/apparmor.d/abi/4.0 && -x /usr/sbin/apparmor_parser ]] || die "need AppArmor 4"
 [[ ! -L /etc/apparmor.d/disable/hnieoj-jplag-bwrap && ! -e /etc/apparmor.d/disable/hnieoj-jplag-bwrap ]] || die "profile disabled at boot"
 [[ $(stat -c %u:%g:%a /usr/bin/bwrap) == 0:0:755 && -z $(dpkg -V bubblewrap) ]] || die "verify bubblewrap package"
 dpkg-query -L bubblewrap | grep -Fx /usr/bin/bwrap >/dev/null || die "install bubblewrap"
 /usr/bin/bwrap --help | grep -F -- '--assert-userns-disabled' >/dev/null || die "upgrade bubblewrap"
 user=$(systemctl show -p User --value "$unit")
 [[ -n $user && $(id -u "$user") -gt 0 ]] || die "need installed backend with a non-root service account"
}
check(){
 preflight
 [[ $(stat -c %U:%G:%a "$dir/bwrap") == "root:$group:750" ]] || die "private binary permissions"
 [[ $(stat -c %u:%g:%a "$profile") == 0:0:644 && $(stat -c %u:%g:%a "$dir/limits.sh") == 0:0:755 ]] || die "policy/helper permissions"
 cmp /usr/bin/bwrap "$dir/bwrap" || die "stale copy: run upgrade"
 cmp "$src/hnieoj-jplag-bwrap" "$profile"
 cmp "$src/50-hnieoj-jplag.conf" "$drop"
 cmp "$src/limits.sh" "$dir/limits.sh"
 grep -Fx 'hnieoj-jplag-bwrap (unconfined)' /sys/kernel/security/apparmor/profiles >/dev/null || die "policy missing"
 systemctl is-active --quiet "$unit" || die "backend inactive"
 pid=$(systemctl show -p MainPID --value "$unit")
 gid=$(getent group "$group" | cut -d: -f3)
 [[ -z $(getent group "$group" | cut -d: -f4) && -z $(getent passwd | awk -F: -v g="$gid" '$4==g') ]] || die "group must be dedicated"
 grep '^Groups:' "/proc/$pid/status" | grep -w "$gid" >/dev/null || die "restart required"
 grep -Eq '^NoNewPrivs:[[:space:]]+1$' "/proc/$pid/status" || die "NoNewPrivileges missing"
 leaf=/sys/fs/cgroup$(systemctl show -p ControlGroup --value "$unit")/hnieoj-similarity
 [[ $(stat -c %U:%G:%a "$leaf") == "root:$group:750" ]] || die "inaccessible cgroup"
 while read -r name value; do
  [[ $(cat "$leaf/$name") == "$value" ]] || die "$name mismatch"
 done <<EOF
cpu.max 50000 100000
cpu.weight 10
memory.max 805306368
memory.swap.max 0
memory.oom.group 1
pids.max 64
cgroup.max.descendants 0
EOF
 [[ -z $(cat "$leaf/cgroup.procs") ]] || die "sandbox busy"
 for f in cgroup.procs cgroup.kill; do [[ $(stat -c %u "$leaf/$f") == "$(id -u "$user")" ]] || die "missing $f permission"; done
 systemd-run --collect --wait --quiet --pipe -p "User=$user" -p "SupplementaryGroups=$group" -p NoNewPrivileges=yes \
  "$dir/bwrap" --unshare-all --unshare-user --unshare-cgroup --disable-userns --assert-userns-disabled \
  --uid 65534 --gid 65534 --cap-drop ALL --new-session --die-with-parent --clearenv \
  --proc /proc --remount-ro /proc --ro-bind /bin/cat /cat --ro-bind /lib/x86_64-linux-gnu/libc.so.6 /lib/x86_64-linux-gnu/libc.so.6 \
  --ro-bind /lib64/ld-linux-x86-64.so.2 /lib64/ld-linux-x86-64.so.2 --remount-ro / -- /cat /proc/self/attr/current |
  grep -Fx 'hnieoj-jplag-bwrap (unconfined)' >/dev/null || die "effective label mismatch"
 echo "JPlag sandbox OK ($unit)"
}
replace(){
 local tmp
 tmp=$(mktemp "$(dirname "$2")/.hnieoj.XXXXXX")
 install -o root -g "${4:-root}" -m "$3" "$1" "$tmp"
 mv -fT "$tmp" "$2"
}
restart(){
 systemctl daemon-reload
 systemctl restart "$unit"
}
remove(){
 rm -f "$dir/bwrap"
 if grep -q '^hnieoj-jplag-bwrap ' /sys/kernel/security/apparmor/profiles; then
  apparmor_parser -R "$profile"
 fi
 rm -f "$drop" "$profile" "$dir/limits.sh" "$dir/unit"
 restart
}
restore(){
 [[ $(cat "$state/unit") == "$unit" ]] || die "wrong backup"
 if [[ -f $state/empty ]]; then remove; return; fi
 for f in "${files[@]}"; do
  cp -p "$state/${f##*/}" "$f.restore"
  mv -fT "$f.restore" "$f"
 done
 apparmor_parser -r "$profile"
 restart
}
case "$action" in
 check) check; exit ;;
 rollback) restore; exit ;;
 uninstall)
  [[ -e $dir/unit ]] || exit 0
  remove
  exit ;;
 install|upgrade) preflight ;;
 *) die "usage: sudo bash setup.sh install|check|upgrade|rollback|uninstall [name.service]" ;;
esac
apparmor_parser -Q "$src/hnieoj-jplag-bwrap"
if ! getent group "$group" >/dev/null; then groupadd --system "$group"; fi
gid=$(getent group "$group" | cut -d: -f3)
[[ $gid -gt 0 && -z $(getent group "$group" | cut -d: -f4) && -z $(getent passwd | awk -F: -v g="$gid" '$4==g') ]] || die "group must be dedicated"
install -d -m 0755 "$dir" "$(dirname "$drop")"
install -d -m 0700 "$state"
if [[ -e $dir/unit ]]; then
 cp -p "${files[@]}" "$state/"
 rm -f "$state/empty"
else
 echo "$unit" >"$state/unit"
 touch "$state/empty"
fi
trap 'rc=$?; trap - EXIT; if ((rc)); then echo "Rolling back JPlag" >&2; restore; fi; exit "$rc"' EXIT
replace "$state/unit" "$dir/unit" 0644
replace "$src/hnieoj-jplag-bwrap" "$profile" 0644
apparmor_parser -r "$profile"
replace "$src/limits.sh" "$dir/limits.sh" 0755
replace "$src/50-hnieoj-jplag.conf" "$drop" 0644
replace /usr/bin/bwrap "$dir/bwrap" 0750 "$group"
restart
check
