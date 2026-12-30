#!/bin/sh
set -eu
PATH=/usr/sbin:/usr/bin:/sbin:/bin
unit=$1
rel=$(systemctl show -p ControlGroup --value "$unit")
user=$(systemctl show -p User --value "$unit")
[ "$(id -u "$user")" -gt 0 ]
[ "${rel##*/}" = "$unit" ]
cd "/sys/fs/cgroup$rel"
echo '+cpu +pids +memory' >cgroup.subtree_control
mkdir -p hnieoj-similarity
cd hnieoj-similarity
chgrp hnieoj-jplag .
chmod 0750 .
echo '50000 100000' >cpu.max
echo 10 >cpu.weight
echo 805306368 >memory.max
echo 0 >memory.swap.max
echo 1 >memory.oom.group
echo 64 >pids.max
echo 0 >cgroup.max.descendants
chown "$user" cgroup.procs cgroup.kill
