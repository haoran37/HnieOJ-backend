package similarity

import (
	"bytes"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"
)

const privateWrap = "/usr/libexec/hnieoj/jplag/bwrap"

func trustedFile(path string, mode os.FileMode) bool {
	for p := path; ; p = filepath.Dir(p) {
		fi, err := os.Lstat(p)
		if err != nil || fi.Sys().(*syscall.Stat_t).Uid != 0 || fi.Mode()&0022 != 0 {
			return false
		}
		if p == path {
			if !fi.Mode().IsRegular() || fi.Mode() != mode {
				return false
			}
			if p == privateWrap {
				g, err := user.LookupGroup("hnieoj-jplag")
				if err != nil || g.Gid == "0" || g.Gid != strconv.FormatUint(uint64(fi.Sys().(*syscall.Stat_t).Gid), 10) {
					return false
				}
			}
		} else if !fi.IsDir() {
			return false
		}
		if p == "/" {
			return true
		}
	}
}

// IsolationInstalled checks the static prerequisites. The cgroup and kernel
// label are checked again at execution, including for already verified JDKs.
func IsolationInstalled() bool {
	if !trustedFile(privateWrap, 0750) || !trustedFile("/usr/bin/bwrap", 0755) || !trustedFile("/etc/apparmor.d/hnieoj-jplag-bwrap", 0644) {
		return false
	}
	v, e := os.ReadFile("/proc/sys/kernel/apparmor_restrict_unprivileged_userns")
	if e != nil || string(v) != "1\n" {
		return false
	}
	a, e := os.ReadFile(privateWrap)
	if e != nil || len(a) == 0 {
		return false
	}
	b, e := os.ReadFile("/usr/bin/bwrap")
	return e == nil && bytes.Equal(a, b)
}

// Check the effective kernel label and sandbox state before starting any JVM.
// No user-controlled shell fragments, no inherited environment, no network tools.
const guard = `
set -eu
[ "$(/bin/cat /proc/self/attr/current)" = "hnieoj-jplag-bwrap (unconfined)" ]
[ "$(/bin/cat /proc/self/cgroup)" = "0::/" ]
n=0
while read -r key val rest; do
 case "$key" in
 Uid:|Gid:) [ "$val" = 65534 ] ;;
 CapInh:|CapPrm:|CapEff:|CapBnd:|CapAmb:) [ "$val" = 0000000000000000 ] ;;
 NoNewPrivs:) [ "$val" = 1 ] ;;
 *) continue ;;
 esac
 n=$((n+1))
done </proc/self/status
[ "$n" = 8 ]
lo=0
while read -r iface rest; do
 case "$iface" in lo:) lo=1 ;; *:) exit 125 ;; esac
done </proc/net/dev
[ "$lo" = 1 ]
root=0 proc=0 tmp=0
while read -r dev path fs opts rest; do
 case "$path:$fs:$opts" in
 /:tmpfs:ro,*) root=1 ;;
 /proc:proc:ro,*) proc=1 ;;
 /tmp:tmpfs:rw,*size=131072k*) tmp=1 ;;
 *:*:ro,*) ;;
 *) exit 125 ;;
 esac
done </proc/mounts
[ "$root$proc$tmp" = 111 ]
[ ! -e /etc ] && [ ! -e /sys ] && [ ! -e /home ] || exit 125
`
