#!/usr/bin/env bash
set -euo pipefail

# HnieOJ 单机一键部署 / 升级脚本（Ubuntu 24.04 x86-64 + systemd）
# 说明：
# - 在线模式需要前后端仓库均已推送相同 Tag 并完成 GitHub Release 发布。
# - 压测或内网离线环境可通过 --offline-dir 指向本地产物目录完成验证。

INSTALL_DIR="/opt/hnieoj"
BACKEND_REPO="haoran37/HnieOJ-backend"
FRONTEND_REPO="haoran37/HnieOJ"
BACKEND_ASSET="hnieoj-linux-amd64.tar.gz"
FRONTEND_ASSET="hnieoj-web.tar.gz"
SUM_ASSET="SHA256SUMS"

VERSION=""
OFFLINE_DIR=""
WITH_JPLAG=0
SKIP_TOOLCHAIN=0
LISTEN_ADDR=""
MIRROR=""

usage() {
  cat <<'EOF'
用法: sudo bash deploy/quick-install.sh [选项]

选项:
  --version <vX.Y.Z>          指定要安装的 Release Tag（如 v0.1.0）；未指定时自动查询最新正式版
  --offline-dir <dir>         离线安装目录（需包含后端压缩包、前端压缩包与校验文件）
                              支持统一 SHA256SUMS，或分开的 backend.SHA256SUMS / frontend.SHA256SUMS
  --with-jplag                安装并初始化站内 JPlag 查重沙箱（需 Ubuntu 24.04 + AppArmor 4 + bubblewrap）
  --skip-toolchain            跳过 apt-get 安装 C/C++/Python/Go/Java 工具链
  --addr <host:port>          写入或更新 /opt/hnieoj/site.env 中的 OJ_ADDR（默认 127.0.0.1:8800）
  --mirror <url-prefix>       GitHub 下载加速前缀（如 https://gh-proxy.example/）
  --backend-repo <owner/repo> 覆盖后端 GitHub 仓库（默认 haoran37/HnieOJ-backend）
  --frontend-repo <owner/repo>覆盖前端 GitHub 仓库（默认 haoran37/HnieOJ）
  -h, --help                  显示帮助信息
EOF
}

die() {
  echo "[HnieOJ 错误] $*" >&2
  exit 1
}

log() {
  echo "[HnieOJ] $*"
}

need_cmd() {
  command -v "$1" >/dev/null 2>&1 || die "缺少依赖命令: $1"
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --version)
      [[ $# -ge 2 ]] || die "--version 缺少参数"
      VERSION="$2"
      shift 2
      ;;
    --offline-dir)
      [[ $# -ge 2 ]] || die "--offline-dir 缺少参数"
      OFFLINE_DIR="$2"
      shift 2
      ;;
    --with-jplag)
      WITH_JPLAG=1
      shift
      ;;
    --skip-toolchain)
      SKIP_TOOLCHAIN=1
      shift
      ;;
    --addr)
      [[ $# -ge 2 ]] || die "--addr 缺少参数"
      LISTEN_ADDR="$2"
      shift 2
      ;;
    --mirror)
      [[ $# -ge 2 ]] || die "--mirror 缺少参数"
      MIRROR="$2"
      shift 2
      ;;
    --backend-repo)
      [[ $# -ge 2 ]] || die "--backend-repo 缺少参数"
      BACKEND_REPO="$2"
      shift 2
      ;;
    --frontend-repo)
      [[ $# -ge 2 ]] || die "--frontend-repo 缺少参数"
      FRONTEND_REPO="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      die "未知参数: $1（使用 --help 查看用法）"
      ;;
  esac
done

[[ "$(id -u)" -eq 0 ]] || die "请使用 root 或 sudo 运行本脚本"
[[ "$(uname -s)" == "Linux" ]] || die "仅支持 Linux 环境"
[[ "$(uname -m)" == "x86_64" ]] || die "当前一键脚本仅支持 x86_64（amd64）架构"
need_cmd tar
need_cmd sha256sum
need_cmd systemctl
if [[ -z "$OFFLINE_DIR" ]]; then
  need_cmd curl
fi

if [[ -n "$VERSION" && ! "$VERSION" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-(alpha|beta|rc)\.[0-9]+)?$ ]]; then
  die "版本号格式无效: $VERSION（示例：v0.1.0 或 v0.1.0-rc.1）"
fi

if [[ -n "$MIRROR" ]]; then
  MIRROR="${MIRROR%/}/"
fi

download_file() {
  local raw_url="$1"
  local dest="$2"
  local url="${MIRROR}${raw_url}"
  log "下载: $url"
  curl -fSL --retry 3 --connect-timeout 15 --max-time 300 -o "$dest" "$url" \
    || die "下载失败: $url"
}

resolve_latest_tag() {
  local api_url="https://api.github.com/repos/${BACKEND_REPO}/releases/latest"
  local body tag
  body="$(curl -fsSL --connect-timeout 15 --max-time 30 "$api_url")" \
    || die "无法获取最新 Release（仓库 ${BACKEND_REPO} 可能尚未发布正式 Release）。请使用 --version 指定预发布 Tag，或使用 --offline-dir 进行离线安装。"
  tag="$(printf '%s' "$body" | tr -d '\r\n' | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
  [[ -n "$tag" ]] || die "未能解析最新 Release Tag，请使用 --version <vX.Y.Z> 显式指定"
  printf '%s' "$tag"
}

verify_checksum() {
  local sum_file="$1"
  local archive_name="$2"
  local archive_dir="$3"
  local line expected
  line="$(tr -d '\r' < "$sum_file" | awk -v f="$archive_name" '{name=$2; sub(/^\*/, "", name); sub(/^\.\//, "", name); if (name==f) {print $1; exit}}')"
  expected="$line"
  [[ -n "$expected" ]] || die "校验文件 $sum_file 中未找到 $archive_name 的 SHA-256 记录"
  [[ "$expected" =~ ^[0-9a-fA-F]{64}$ ]] || die "校验摘要格式无效: $expected"
  (
    cd "$archive_dir"
    printf '%s  %s\n' "$expected" "$archive_name" | sha256sum -c -
  ) || die "$archive_name SHA-256 校验失败，已中止安装"
}

update_site_env_addr() {
  local env_file="${INSTALL_DIR}/site.env"
  local addr="$1"
  touch "$env_file"
  chmod 0600 "$env_file"
  local tmp_env
  tmp_env="$(mktemp "${INSTALL_DIR}/.site.env.XXXXXX")"
  grep -v '^OJ_ADDR=' "$env_file" > "$tmp_env" || true
  printf 'OJ_ADDR=%s\n' "$addr" >> "$tmp_env"
  chmod 0600 "$tmp_env"
  mv -f "$tmp_env" "$env_file"
}

TMPDIR="$(mktemp -d -t hnieoj-install.XXXXXX)"
trap 'rm -rf "$TMPDIR"' EXIT

mkdir -p "$TMPDIR/backend" "$TMPDIR/frontend" "$TMPDIR/stage-backend" "$TMPDIR/stage-frontend"

if [[ -n "$OFFLINE_DIR" ]]; then
  [[ -d "$OFFLINE_DIR" ]] || die "离线目录不存在: $OFFLINE_DIR"
  [[ -f "$OFFLINE_DIR/$BACKEND_ASSET" ]] || die "缺少后端压缩包: $OFFLINE_DIR/$BACKEND_ASSET"
  [[ -f "$OFFLINE_DIR/$FRONTEND_ASSET" ]] || die "缺少前端压缩包: $OFFLINE_DIR/$FRONTEND_ASSET"

  cp "$OFFLINE_DIR/$BACKEND_ASSET" "$TMPDIR/backend/$BACKEND_ASSET"
  cp "$OFFLINE_DIR/$FRONTEND_ASSET" "$TMPDIR/frontend/$FRONTEND_ASSET"

  if [[ -f "$OFFLINE_DIR/backend.$SUM_ASSET" ]]; then
    cp "$OFFLINE_DIR/backend.$SUM_ASSET" "$TMPDIR/backend/$SUM_ASSET"
  elif [[ -f "$OFFLINE_DIR/$SUM_ASSET" ]]; then
    cp "$OFFLINE_DIR/$SUM_ASSET" "$TMPDIR/backend/$SUM_ASSET"
  else
    die "离线目录缺少后端校验文件（SHA256SUMS 或 backend.SHA256SUMS）"
  fi

  if [[ -f "$OFFLINE_DIR/frontend.$SUM_ASSET" ]]; then
    cp "$OFFLINE_DIR/frontend.$SUM_ASSET" "$TMPDIR/frontend/$SUM_ASSET"
  elif [[ -f "$OFFLINE_DIR/$SUM_ASSET" ]]; then
    cp "$OFFLINE_DIR/$SUM_ASSET" "$TMPDIR/frontend/$SUM_ASSET"
  else
    die "离线目录缺少前端校验文件（SHA256SUMS 或 frontend.SHA256SUMS）"
  fi
  log "使用离线目录: $OFFLINE_DIR"
else
  if [[ -z "$VERSION" ]]; then
    VERSION="$(resolve_latest_tag)"
  fi
  log "准备安装 HnieOJ ${VERSION}"

  BACKEND_BASE="https://github.com/${BACKEND_REPO}/releases/download/${VERSION}"
  FRONTEND_BASE="https://github.com/${FRONTEND_REPO}/releases/download/${VERSION}"

  download_file "${BACKEND_BASE}/${BACKEND_ASSET}" "$TMPDIR/backend/$BACKEND_ASSET"
  download_file "${BACKEND_BASE}/${SUM_ASSET}" "$TMPDIR/backend/$SUM_ASSET"
  download_file "${FRONTEND_BASE}/${FRONTEND_ASSET}" "$TMPDIR/frontend/$FRONTEND_ASSET"
  download_file "${FRONTEND_BASE}/${SUM_ASSET}" "$TMPDIR/frontend/$SUM_ASSET"
fi

log "校验压缩包 SHA-256..."
verify_checksum "$TMPDIR/backend/$SUM_ASSET" "$BACKEND_ASSET" "$TMPDIR/backend"
verify_checksum "$TMPDIR/frontend/$SUM_ASSET" "$FRONTEND_ASSET" "$TMPDIR/frontend"

log "预解压校验目录结构..."
tar --no-same-owner --no-same-permissions -xzf "$TMPDIR/backend/$BACKEND_ASSET" -C "$TMPDIR/stage-backend"
tar --no-same-owner --no-same-permissions -xzf "$TMPDIR/frontend/$FRONTEND_ASSET" -C "$TMPDIR/stage-frontend"

[[ -f "$TMPDIR/stage-backend/hnieoj" ]] || die "后端包缺少 hnieoj 可执行文件"
[[ -f "$TMPDIR/stage-backend/deploy/install.sh" ]] || die "后端包缺少 deploy/install.sh"
[[ -f "$TMPDIR/stage-frontend/index.html" ]] || die "前端包缺少 index.html"
if [[ "$WITH_JPLAG" -eq 1 && ! -f "$TMPDIR/stage-backend/deploy/jplag/setup.sh" ]]; then
  die "当前后端包不包含 deploy/jplag/setup.sh，无法启用 --with-jplag"
fi

if [[ "$SKIP_TOOLCHAIN" -eq 0 ]]; then
  if command -v apt-get >/dev/null 2>&1; then
    PACKAGES=(gcc g++ python3 golang-go openjdk-17-jdk-headless)
    if [[ "$WITH_JPLAG" -eq 1 ]]; then
      PACKAGES+=(apparmor bubblewrap)
    fi
    log "安装语言工具链与系统依赖: ${PACKAGES[*]}"
    DEBIAN_FRONTEND=noninteractive apt-get update
    DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends "${PACKAGES[@]}"
  else
    log "未检测到 apt-get，跳过自动安装语言工具链，请自行确保编译器可用"
  fi
fi

mkdir -p "$INSTALL_DIR"
TS="$(date +%Y%m%d%H%M%S)"
BACKUP_DIR=""

if [[ -f "$INSTALL_DIR/hnieoj" || -d "$INSTALL_DIR/web" || -d "$INSTALL_DIR/deploy" ]]; then
  BACKUP_DIR="${INSTALL_DIR}/.backup-${TS}"
  mkdir -m 0700 -p "$BACKUP_DIR"
  log "检测到已有安装，停止服务并备份旧程序与静态文件至 ${BACKUP_DIR}（保留 data/ 与 site.env）..."
  systemctl stop hnieoj.service >/dev/null 2>&1 || true
  if [[ -f "$INSTALL_DIR/hnieoj" ]]; then cp -a "$INSTALL_DIR/hnieoj" "$BACKUP_DIR/hnieoj"; fi
  if [[ -d "$INSTALL_DIR/deploy" ]]; then cp -a "$INSTALL_DIR/deploy" "$BACKUP_DIR/deploy"; fi
  if [[ -d "$INSTALL_DIR/web" ]]; then mv "$INSTALL_DIR/web" "$BACKUP_DIR/web"; fi
fi

log "部署后端文件至 ${INSTALL_DIR}..."
rm -rf "$INSTALL_DIR/deploy"
cp -a "$TMPDIR/stage-backend/." "$INSTALL_DIR/"
chmod 0755 "$INSTALL_DIR/hnieoj"
chmod -R go-w "$INSTALL_DIR/deploy"

log "部署前端静态文件至 ${INSTALL_DIR}/web..."
mkdir -p "$INSTALL_DIR/web"
cp -a "$TMPDIR/stage-frontend/." "$INSTALL_DIR/web/"
chmod -R go-w,a+rX "$INSTALL_DIR/web"

if [[ -n "$LISTEN_ADDR" ]]; then
  log "写入 OJ_ADDR=${LISTEN_ADDR} 至 ${INSTALL_DIR}/site.env"
  update_site_env_addr "$LISTEN_ADDR"
fi

log "执行 systemd 安装与启动..."
if [[ "$WITH_JPLAG" -eq 1 ]]; then
  sh "$INSTALL_DIR/deploy/install.sh" --with-jplag
else
  sh "$INSTALL_DIR/deploy/install.sh"
fi

# 探测健康检查地址
PROBE_ADDR="127.0.0.1:8800"
if [[ -f "$INSTALL_DIR/site.env" ]]; then
  env_addr="$(grep '^OJ_ADDR=' "$INSTALL_DIR/site.env" | tail -n 1 | cut -d= -f2- || true)"
  if [[ -n "$env_addr" ]]; then
    PROBE_ADDR="${env_addr/0.0.0.0:/127.0.0.1:}"
    PROBE_ADDR="${PROBE_ADDR/\[::\]:/[::1]:}"
    if [[ "$PROBE_ADDR" == :* ]]; then
      PROBE_ADDR="127.0.0.1${PROBE_ADDR}"
    fi
  fi
fi

if command -v curl >/dev/null 2>&1; then
  log "等待健康检查 http://${PROBE_ADDR}/api/health ..."
  ok=0
  for _ in $(seq 1 20); do
    if curl -fsS --max-time 2 "http://${PROBE_ADDR}/api/health" >/dev/null 2>&1; then
      ok=1
      break
    fi
    sleep 1
  done
  if [[ "$ok" -eq 1 ]]; then
    log "健康检查通过！"
  else
    echo "[HnieOJ 警告] 健康检查暂未通过，请执行 journalctl -u hnieoj -n 50 排查。" >&2
  fi
fi

cat <<EOF

========================================
HnieOJ 部署完成
  安装目录: ${INSTALL_DIR}
  服务状态: systemctl status hnieoj hnieoj-control.path
  默认入口: http://${PROBE_ADDR}
  初始密码: ${INSTALL_DIR}/data/initial-password.txt（首次登录后请立即修改密码并删除该文件）
EOF
if [[ -n "$BACKUP_DIR" ]]; then
  echo "  升级备份: ${BACKUP_DIR}"
fi
cat <<'EOF'
后续步骤:
  1. 进入后台「系统管理 → 判题机管理」下载并启动预设版本 go-judge（切勿公开 5050 端口）。
  2. 面向公网提供服务时请配置 HTTPS 反向代理，并在 /opt/hnieoj/site.env 中设置 OJ_HTTPS=1。
  3. 备份时请停止 hnieoj 服务并完整备份 data/ 目录与 site.env。
========================================
EOF
