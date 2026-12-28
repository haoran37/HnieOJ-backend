#!/bin/sh
set -eu
cd /opt/hnieoj
# 只处理固定动作。读取下载/上传文件时降权，在管理员目录内仅对照硬编码官方白名单独立校验后原子替换。
if [ -f control/stop ]; then
    trap 'rm -f control/stop' EXIT
    systemctl stop hnieoj-judge.service
    mv -fT control/stop control/stop.ok
    trap - EXIT
elif [ -f control/restart ]; then
    trap 'rm -f control/restart go-judge.next' EXIT
    ver="$(head -n 1 control/restart | tr -d '\r\n ' || true)"
    [ -n "$ver" ] || exit 1
    case "$(uname -m)" in
        x86_64) arch=amd64 ;;
        aarch64) arch=arm64 ;;
        *) exit 1 ;;
    esac
    case "${ver}:${arch}" in
        1.14.2:amd64) sum="0f38f7a09a4c583585852f54ebdf08b6b852fdc659fed104363d1151ce1f95a8" ;;
        1.14.2:arm64) sum="c24ada7327ffd50a1bb60f3c846acfe557f2772593ce9f078900dc5b55a2fbdc" ;;
        1.14.1:amd64) sum="9fae8eb5d47503cdd26bd01df5fe1857d9c001e68f6e2e48e0c7b0f93720327e" ;;
        1.14.1:arm64) sum="b8dfa8d70cc301f78eaf7be4813e1806c2c502f9f095cb682ba619c0d4868d9a" ;;
        1.14.0:amd64) sum="b49c711f22dfce6c2d3620ff71eb9bc284de5d474ffe73b286b7ede64d72c634" ;;
        1.14.0:arm64) sum="6d2e8ba9573efd3b75366b3c5a1139f35a799f09a7c0a615fb228df072661dba" ;;
        1.13.3:amd64) sum="509782f8959987256d99ac6dc8062ec593d776f291401c8e0c28bdc48dcd1880" ;;
        1.13.3:arm64) sum="dbc21dfdb9e72a6584b697ea1bb2f29e47349aa3ad8d1d75e70911539b0e03d7" ;;
        *) exit 1 ;;
    esac
    src="data/judges/go-judge_${ver}_linux_${arch}"
    if [ ! -f "$src" ] && [ "$ver" = "1.14.2" ]; then
        src="data/go-judge_1.14.2_linux_${arch}"
    fi
    runuser -u hnieoj -- head -c 67108864 "$src" >go-judge.next
    echo "$sum  go-judge.next" | sha256sum -c -
    chmod 0755 go-judge.next
    mv -f go-judge.next go-judge
    systemctl restart hnieoj-judge.service
    mv -fT control/restart control/restart.ok
    trap - EXIT
fi
