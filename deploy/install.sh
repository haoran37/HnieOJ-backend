#!/bin/sh
set -eu
case "${1:-}" in ''|--with-jplag) ;; *) echo 'usage: sh deploy/install.sh [--with-jplag]' >&2; exit 2 ;; esac
cd /opt/hnieoj
# 从 Windows 打包的文件可能带有组写入权限。
chmod -R go-w deploy
if [ -d web ]; then chmod -R go-w web; fi
id hnieoj >/dev/null 2>&1 || useradd --system --home-dir /opt/hnieoj --shell /usr/sbin/nologin hnieoj
install -d -o hnieoj -g hnieoj -m 0700 data control
install -m 0644 deploy/hnieoj*.service deploy/hnieoj-control.path /etc/systemd/system/
install -m 0644 deploy/judge-control.sh .
chmod 0755 hnieoj
systemctl daemon-reload
systemctl enable --now hnieoj-control.path
systemctl enable hnieoj.service
if [ "${1:-}" = "--with-jplag" ]; then
    exec bash deploy/jplag/setup.sh install
fi
systemctl restart hnieoj.service
