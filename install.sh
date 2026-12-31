#!/usr/bin/env bash
# One-file Linux installer for leap. Downloads only from the upstream releases.
set -euo pipefail
umask 077

repo=https://github.com/ai-ops-om/leap
binary=/usr/local/bin/leap
unit=/etc/systemd/system/leap.service
data=/var/lib/leap
start_cmd="ExecStart=$binary --data-dir $data --listen"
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
      if [[ -f $tmp/previous.service ]]; then
        mv -fT "$tmp/previous.service" "$unit" || echo "请检查原服务配置 $tmp/previous.service" >&2
      fi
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
  if [[ -n $tmp && ! -f $tmp/previous && ! -f $tmp/previous.service ]]; then rm -rf -- "$tmp"; fi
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
$start_cmd :8080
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

# Discovery only affects the displayed URL. Behind NAT, bind to local
# interfaces and let the provider forward traffic to the server.
public_host() {
  local ip endpoint
  for endpoint in https://api.ipify.org https://api64.ipify.org; do
    ip=$(curl -q -fsS --noproxy '*' --max-time 4 --max-filesize 64 "$endpoint" 2>/dev/null) || continue
    if [[ $ip =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]] &&
      awk -F. '{ for(i=1;i<=4;i++) if ($i>255) exit 1 }' <<<"$ip"; then
      printf '%s' "$ip"
      return 0
    fi
    if [[ $ip =~ ^[23][[:xdigit:]]{3}:[[:xdigit:]:]+$ && ${#ip} -le 39 ]]; then
      printf '[%s]' "$ip"
      return 0
    fi
  done
  return 1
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

fetch_verified() {
  local actual expected
  download -o "$tmp/SHA256SUMS" "$repo/releases/download/$version/SHA256SUMS"
  expected=$(awk -v file="$asset" '$2 == file {print $1}' "$tmp/SHA256SUMS")
  [[ $expected =~ ^[0-9a-f]{64}$ ]] || fail "校验文件中缺少有效的 $asset 记录。"
  download -o "$tmp/leap" "$repo/releases/download/$version/$asset"
  actual=$(sha256sum "$tmp/leap")
  actual=${actual%% *}
  [[ $actual == "$expected" ]] || fail 'SHA-256 校验不一致，未替换现有程序。'
  chmod 0755 "$tmp/leap"
}

# These functions are installed as a fixed, root-owned worker. No shell
# commands, URLs, or executable files are accepted from the running web app.
update_status() {
  printf '%s %s\n' "$1" "$version" > /run/leap-update.status.new
  chmod 0644 /run/leap-update.status.new
  mv -fT /run/leap-update.status.new /run/leap-update.status
}

finish_update() {
  local rc=$?
  trap - EXIT
  set +e
  if (( rc != 0 )); then
    if [[ -n $tmp && -f $tmp/previous ]]; then
      if mv -fT "$tmp/previous" "$binary" && systemctl restart leap.service && ready; then
        update_status rolled_back
      else
        update_status recovery_failed
      fi
    else
      update_status failed
    fi
  fi
  rm -f -- "$request"
  if [[ -n $tmp && ! -e $tmp/previous ]]; then rm -rf -- "$tmp"; fi
  exit "$rc"
}

online_update() {
  local latest
  # Read only the strictly validated basename. Never open files from the app.
  for request in /run/leap/update-v*; do
    version=${request##*/update-}
    if [[ ! $version =~ ^v[0-9]{1,9}\.[0-9]{1,9}\.[0-9]{1,9}$ ]]; then
      rm -f -- "$request"
      continue
    fi
    trap finish_update EXIT
    trap 'exit 143' TERM HUP INT
    exec 9>/run/leap-install.lock
    flock -n 9 || fail '已有安装任务正在运行。'
    update_status downloading
    latest=$(download -o /dev/null -w '%{url_effective}' "$repo/releases/latest")
    [[ $latest == "$repo/releases/tag/$version" ]] || fail '版本已变化，请重新检查。'
    tmp=$(mktemp -d /usr/local/bin/.leap-update.XXXXXXXX)
    fetch_verified
    update_status restarting
    ln "$binary" "$tmp/previous"
    mv -fT "$tmp/leap" "$binary"
    systemctl restart leap.service
    ready || fail '新版未正常启动，正在回滚。'
    rm -f -- "$tmp/previous"
    update_status success
    return 0
  done
}

install_updater() {
  local service=/etc/systemd/system/leap-update.service watcher=/etc/systemd/system/leap-update.path
  local worker=/usr/local/libexec/leap-update dropin=/etc/systemd/system/leap.service.d/online-update.conf
  local file
  for file in "$worker" "$service" "$watcher" "$dropin"; do
    if [[ -L $file ]] || { [[ -e $file ]] && ! grep -Fxq "$marker" "$file"; }; then
      fail "$file 已有自定义配置，未覆盖。"
    fi
  done
  # The installer may run via a pipe. Copy only its fixed helper functions.
  {
    echo '#!/usr/bin/env bash'
    echo "$marker"
    echo 'set -euo pipefail'
    echo 'umask 077'
    echo 'tmp='
    printf 'repo=%q\nbinary=%q\nasset=%q\n' "$repo" "$binary" "$asset"
    declare -f fail download fetch_verified ready update_status finish_update online_update
    echo 'online_update'
  } > "$tmp/worker"
  cat >"$tmp/dropin" <<UNIT
$marker
[Service]
RuntimeDirectory=leap
RuntimeDirectoryMode=0700
Environment=LEAP_SYSTEMD_UPDATE=1
UNIT
  cat >"$tmp/service" <<UNIT
$marker
[Unit]
Description=Install a verified leap release
[Service]
Type=oneshot
ExecStart=$worker
TimeoutStartSec=25min
ProtectHome=yes
PrivateTmp=yes
NoNewPrivileges=yes
UNIT
  cat >"$tmp/watcher" <<UNIT
$marker
[Unit]
Description=Watch for leap update requests
[Path]
PathExistsGlob=/run/leap/update-v*
Unit=leap-update.service
[Install]
WantedBy=multi-user.target
UNIT
  install -D -m 0755 "$tmp/worker" "$worker"
  install -D -m 0644 "$tmp/service" "$service"
  install -D -m 0644 "$tmp/watcher" "$watcher"
  install -D -m 0644 "$tmp/dropin" "$dropin"
}


main() {
  local arch asset latest version tool code host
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
    if ! grep -Fxq "$start_cmd 127.0.0.1:8080" "$unit" && ! grep -Fxq "$start_cmd :8080" "$unit"; then
      fail "检测到自定义启动参数，未修改 $unit。请手动检查 --listen 参数。"
    fi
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
  fetch_verified
  install_updater

  if [[ $previous == yes ]]; then
    if grep -Fxq "$start_cmd 127.0.0.1:8080" "$unit"; then
      # Migrate just the original managed listener. Preserve other unit settings.
      awk -v cmd="$start_cmd" '$0 == cmd " 127.0.0.1:8080" { $0 = cmd " :8080" } { print }' "$unit" >"$tmp/leap.service"
    fi
  else
    write_service
  fi
  if [[ -f $tmp/leap.service ]]; then
    stage=$(mktemp /etc/systemd/system/.leap.XXXXXXXX)
    install -m 0644 "$tmp/leap.service" "$stage"
  fi
  if [[ $previous == yes ]]; then
    if [[ -n $stage ]]; then cp -p "$unit" "$tmp/previous.service"; fi
    ln "$binary" "$tmp/previous"
  fi
  rollback=yes
  if [[ -n $stage ]]; then mv -fT "$stage" "$unit"; stage=; fi
  mv -fT "$tmp/leap" "$binary"
  systemctl daemon-reload
  systemctl enable --now leap-update.path
  systemctl enable leap.service
  systemctl restart leap.service
  ready || fail '启动未通过检查，请检查 80、443、8080 端口及 journalctl -u leap.service 日志。'
  rollback=no
  rm -f -- "$tmp/previous" "$tmp/previous.service"
  echo "leap $version 安装完成，已启动并设置开机自启。数据目录：$data"
  if host=$(public_host); then
    printf '后台访问地址：http://%s:8080/\n' "$host"
  else
    echo '未能识别公网 IP，请用云服务器控制台的公网 IP 打开 http://服务器公网IP:8080/'
  fi
  if [[ -f $data/setup-code && ! -L $data/setup-code ]]; then
    read -r code < "$data/setup-code" || code=
    if [[ $code =~ ^[A-Za-z0-9_-]{32}$ ]]; then
      printf '首次使用初始化码：%s\n' "$code"
    fi
  else
    echo '已完成初始化，请使用原管理员密码登录。'
  fi
  echo '后台使用 HTTP。请在安全组和防火墙中仅允许你的管理 IP 访问 TCP 8080。'
}
main
