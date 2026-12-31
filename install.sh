#!/usr/bin/env bash
# One-file Linux installer for leap. Downloads only from the upstream releases.
set -euo pipefail
umask 077

repo=https://github.com/ai-ops-om/leap
binary=/usr/local/bin/leap
unit=/etc/systemd/system/leap.service
data=/var/lib/leap
marker='# Managed by ai-ops-om/leap install.sh'
tmp=
stage=
rollback=no
previous=no
active=no
enabled=no

fail() { printf '安装失败：%s\n' "$*" >&2; exit 1; }

cleanup() {
  local result=$?
  trap - EXIT
  set +e
  if [[ $rollback == yes ]]; then
    echo '正在撤销本次启动，保留数据目录。' >&2
    systemctl stop leap.service >/dev/null 2>&1
    if [[ $enabled == no ]]; then systemctl disable leap.service >/dev/null 2>&1; fi
    if [[ $previous == yes ]]; then
      mv -fT "$tmp/previous" "$binary" || echo "请检查旧程序备份 $tmp/previous" >&2
    elif [[ -e $binary && -e $unit ]]; then
      echo '服务已停止。解决问题后重新运行安装命令即可。' >&2
    else
      rm -f -- "$unit"
    fi
    systemctl daemon-reload
    if [[ $active == yes ]]; then systemctl start leap.service; fi
  fi
  if [[ -n $stage ]]; then rm -f -- "$stage"; fi
  if [[ -n $tmp && ! -f $tmp/previous ]]; then rm -rf -- "$tmp"; fi
  exit "$result"
}

download() {
  curl -q -fsSL --proto '=https' --retry 3 --connect-timeout 15 --max-time 300 "$@"
}

write_service() {
  cat >"$tmp/leap.service" <<UNIT
$marker
[Unit]
Description=leap site gateway
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
DynamicUser=yes
User=leap
StateDirectory=leap
StateDirectoryMode=0700
WorkingDirectory=$data
Environment=HOME=$data
ExecStart=$binary --data-dir $data --listen 127.0.0.1:8080
Restart=on-failure
RestartSec=5s
TimeoutStopSec=30s
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
NoNewPrivileges=yes
PrivateTmp=yes
ProtectHome=yes
ProtectSystem=strict
UMask=0077

[Install]
WantedBy=multi-user.target
UNIT
}

ready() {
  local attempt
  for ((attempt=0; attempt<20; ++attempt)); do
    if systemctl is-active --quiet leap.service &&
      curl -q -fsS --noproxy '*' --max-time 2 http://127.0.0.1:8080/api/status 2>/dev/null | grep -q '"setup_required"'; then
      return 0
    fi
    sleep 1
  done
  return 1
}

main() {
  local arch asset latest version expected actual tool code
  [[ $(uname -s) == Linux ]] || fail '仅支持 Linux 服务器。'
  case "$(uname -m)" in
    x86_64|amd64) arch=amd64 ;;
    aarch64|arm64) arch=arm64 ;;
    *) fail "暂不支持 $(uname -m) 架构，仅支持 x86_64 和 ARM64。" ;;
  esac
  (( EUID == 0 )) || fail '请用 root 运行，或在安装命令中使用 sudo bash。'
  for tool in curl systemctl sha256sum awk grep install mktemp flock; do
    command -v "$tool" >/dev/null || fail "缺少 $tool，请先安装。"
  done
  [[ -d /run/systemd/system ]] || fail '需要使用 systemd 启动的 Linux 服务器。'
  local systemd_version
  systemd_version=$(systemctl --version | awk 'NR == 1 {print $2}')
  [[ $systemd_version =~ ^[0-9]+$ && $systemd_version -ge 235 ]] || fail '需要 systemd 235 或更高版本。'
  exec 9>/run/leap-install.lock
  flock -n 9 || fail '已有安装任务正在运行。'
  if [[ -e $unit || -L $unit ]]; then
    if [[ ! -f $unit || -L $unit ]] || ! grep -Fxq "$marker" "$unit"; then
      fail "$unit 已存在，未覆盖手动配置的服务。"
    fi
    [[ -f $binary && ! -L $binary ]] || fail "请先检查原程序 $binary。"
    previous=yes
    if systemctl is-active --quiet leap.service; then active=yes; fi
    if systemctl is-enabled --quiet leap.service; then enabled=yes; fi
  elif [[ -e $binary || -L $binary || -e $data || -L $data ]] || systemctl cat leap.service &>/dev/null; then
    fail "检测到已有 leap 安装或数据，请先核对 $binary、$unit 和 $data。"
  fi

  # Keep staging on the same filesystem for atomic replacement on upgrade.
  if [[ ! -d /usr/local/bin ]]; then install -d -m 0755 /usr/local/bin; fi
  tmp=$(mktemp -d /usr/local/bin/.leap-install.XXXXXXXX)
  trap cleanup EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM HUP
  asset=leap-linux-$arch
  echo "已识别 Linux $arch，正在查询最新稳定版…"
  latest=$(download -o /dev/null -w '%{url_effective}' "$repo/releases/latest") || fail '无法访问 GitHub Releases。'
  version=${latest##*/}
  [[ $latest == "$repo/releases/tag/$version" && $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] ||
    fail '未找到可用的正式版本。'
  echo "正在下载 leap $version 并校验文件…"
  download -o "$tmp/SHA256SUMS" "$repo/releases/download/$version/SHA256SUMS"
  expected=$(awk -v file="$asset" '$2 == file {print $1}' "$tmp/SHA256SUMS")
  [[ $expected =~ ^[0-9a-f]{64}$ ]] || fail "校验文件中缺少有效的 $asset 记录。"
  download -o "$tmp/leap" "$repo/releases/download/$version/$asset"
  actual=$(sha256sum "$tmp/leap")
  actual=${actual%% *}
  [[ $actual == "$expected" ]] || fail 'SHA-256 校验不一致，未替换现有程序。'
  chmod 0755 "$tmp/leap"

  if [[ $previous == yes ]]; then
    ln "$binary" "$tmp/previous"
  else
    write_service
    stage=$(mktemp /etc/systemd/system/.leap.XXXXXXXX)
    install -m 0644 "$tmp/leap.service" "$stage"
  fi
  rollback=yes
  if [[ $previous == no ]]; then mv -fT "$stage" "$unit"; stage=; fi
  mv -fT "$tmp/leap" "$binary"
  systemctl daemon-reload
  systemctl enable leap.service
  systemctl restart leap.service
  ready || fail '启动未通过检查，请检查 80、443、8080 端口及 journalctl -u leap.service 日志。'
  rollback=no
  rm -f -- "$tmp/previous"
  echo "leap $version 安装完成，已启动并设置开机自启。数据目录：$data"
  echo '在个人电脑上运行以下命令，将用户名和服务器 IP 换成实际值：'
  echo 'ssh -N -L 18080:127.0.0.1:8080 用户名@服务器IP'
  echo '保持 SSH 连接，在浏览器打开 http://127.0.0.1:18080/'
  if [[ -f $data/setup-code && ! -L $data/setup-code ]]; then
    read -r code < "$data/setup-code" || return 0
    if [[ $code =~ ^[A-Za-z0-9_-]{32}$ ]]; then printf '首次使用初始化码：%s\n' "$code"; fi
  fi
}
main
