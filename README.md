# <img src="standalone/ui/favicon.svg" width="36" alt=""> leap · 站点跳转

leap 是一款站点跳转管理工具，支持按优先级选择可用的跳转地址、自动同步 DNS 解析和按需申请 HTTPS 证书。

## 一键安装

适用于使用 systemd 235 或更高版本的 Linux 服务器，支持 x86_64 和 ARM64。请先安装 curl，确认 80、443、8080 端口未被占用，并允许外部访问站点端口 80 和 443。

在服务器终端执行下面的命令。如果已使用 root 登录，去掉 `sudo` 即可。

```sh
curl -fsSL https://raw.githubusercontent.com/ai-ops-om/leap/main/install.sh | sudo bash
```

[安装脚本](install.sh)会识别服务器架构，下载并校验最新稳定版，启动 `leap.service` 并设置开机自启。首次运行请记下终端显示的初始化码。

1. 在个人电脑上打开终端，将下面命令中的用户名和服务器 IP 换成实际值，连接后保持窗口打开。
   ```sh
   ssh -N -L 18080:127.0.0.1:8080 用户名@服务器IP
   ```
2. 打开 [管理后台](http://127.0.0.1:18080/)，输入初始化码，确认公网 IP 并设置登录密码。后台只监听服务器本机，无需向公网开放 8080。
3. 进入[第一次创建站点](#第一次创建站点)添加 DNS 账号和站点。

程序安装在 `/usr/local/bin/leap`，数据保存在 `/var/lib/leap`。再次运行安装命令会更新程序并重启服务，保留站点、账号和证书。升级前建议在「服务器设置 → 备份与恢复」下载备份。

| 常用操作 | 服务器命令 |
| --- | --- |
| 首次设置前查看初始化码 | `sudo cat /var/lib/leap/setup-code` |
| 查看服务状态 | `sudo systemctl status leap` |
| 查看运行日志 | `sudo journalctl -u leap -n 100` |
| 重启服务 | `sudo systemctl restart leap` |

## 手动下载

[最新稳定版](https://github.com/ai-ops-om/leap/releases/latest)提供两个 Linux 二进制。运行 `uname -m` 查看架构，下载对应文件。

| 服务器架构 | 下载文件 |
| --- | --- |
| x86_64 | [leap-linux-amd64](https://github.com/ai-ops-om/leap/releases/latest/download/leap-linux-amd64) |
| aarch64、arm64 | [leap-linux-arm64](https://github.com/ai-ops-om/leap/releases/latest/download/leap-linux-arm64) |

把同一版本的 [SHA256SUMS](https://github.com/ai-ops-om/leap/releases/latest/download/SHA256SUMS) 放在同一目录，执行 `sha256sum --ignore-missing -c SHA256SUMS`。确认下载的文件显示 OK 后再改名并运行。

## 手动运行

1. 按服务器架构选择 Linux amd64（x86_64）或 arm64（aarch64）版本，上传并改名为 `leap`。准备一个专用数据目录，运行账号需要有写入权限和绑定 80/443 端口的权限。
2. 确认云服务器允许外部访问 80 和 443，端口没有被其他网站服务占用。后台建议只监听本机，通过 SSH 端口转发或已有的安全管理网络访问。
3. 运行下面的程序，记录首次启动显示的一次性初始化码。程序需要持续运行。再次启动时使用同一个数据目录。

```sh
chmod +x ./leap
./leap --data-dir ./gateway-data --listen 127.0.0.1:8080
```

在个人电脑上把示例中的用户和服务器地址换成自己的，执行 `ssh -L 18080:127.0.0.1:8080 用户@服务器地址`，然后打开 [管理页面](http://127.0.0.1:18080/)。如果有已解析到这台机器的后台域名，可在上面的启动命令加上 `--admin-domain admin.example.com`，证书就绪后使用该域名的 HTTPS 地址。直接启动程序不指定 `--listen` 时会监听所有网卡的 8080 端口，请限制该端口的网络访问范围。

## 第一次创建站点

1. 首次设置时填写初始化码、服务器公网 IP 和登录密码。IPv4 和 IPv6 至少填写一个。点“自动识别 IP”会通过 ipify 查询出口地址，若与入口地址不同，请填写服务器控制台的公网 IP。
2. 登录后默认进入总览。点左上角“leap”可返回总览，点新手引导的任一项可前往对应页面。以后可在“服务器设置 → 基本设置”修改 IP。
3. 点“DNS 账号 → 添加 DNS 账号”，选择实际托管域名的服务商并填写凭据。点“测试连接并保存”先读取域名列表，连接成功后凭据才会加密保存在本机。
4. 进入“站点管理 → 新建站点”，从 DNS 账号已托管的主域名中选择。默认使用主域名，勾选“添加二级域名”后只填一段前缀（例如 go），系统会自动拼成 go.example.com。逐个或按行填写跳转目标，可选填最多 8 个兜底地址或已有站点。保存并启用会创建或更新对应 IP 记录，Cloudflare 会设为仅 DNS。已有多条同类记录、分线路、CNAME 等冲突时，按页面提示处理后再同步。

## DNS 账号

| 解析商 | 需要填写 |
| --- | --- |
| Cloudflare | API Token，授权区域读取和 DNS 编辑 |
| 阿里云 DNS | AccessKey ID 和 AccessKey Secret |
| 腾讯云 DNSPod | SecretId 和 SecretKey |
| DNSPod（传统 Token） | Token ID 和 Token |
| PowerDNS（自建） | API 地址、服务器 ID 和 API Key |
| AWS Route 53 | Access Key ID 和 Secret Access Key，仅显示公有托管区域 |
| GoDaddy | v3 个人访问令牌（PAT） |
| 火山引擎 DNS | Access Key ID 和 Secret Access Key |

自建 PowerDNS 请启用权威服务器 HTTP API。地址可填 `https://dns.example.com` 或 `https://dns.example.com/api/v1`，反向代理路径前缀也可保留。服务器 ID 留空时使用 `localhost`，它与地址中的主机名是两个不同的设置。容器内的 127.0.0.1 指向容器本身。只列出可写的主区域和 Native 区域。更新时会重新读取记录，避免覆盖多条记录。PowerDNS 以同名同类型的一组记录为单位操作，请避免同时从其他系统编辑同一组记录。可参考 [PowerDNS 接口配置](https://doc.powerdns.com/authoritative/http-api/index.html)和[区域操作说明](https://doc.powerdns.com/authoritative/http-api/zone.html)。

## 备份与恢复

1. 在原机器登录，进入“服务器设置 → 备份与恢复”。设置备份密码，点“下载加密备份”，将密码与 .gwb 文件分开保管。未压缩数据上限为 32 MiB，备份文件上限为 48 MiB。
2. 在目标机器完成首次设置并登录，进入同一页面。如果本机已有内容，请先另行备份。选择 .gwb 文件，输入备份密码和当前机器的管理员密码，确认替换站点、分组、DNS 账号和证书。恢复保留本机登录密码及公网 IP，其他登录会话会退出。旧站点停止跳转，恢复操作不会删除或改写服务商处的记录。
3. 核对“基本设置”里的公网 IP，在“站点管理”点“一键更新所有待处理解析”。站点会在解析同步成功后启用。迁移时请等访问切换成功后再停用原服务器。

## 证书、统计与日志

启用并同步成功的站点在首次 HTTPS 访问时由 Caddy 按需申请证书。证书保存在本机，证书页显示已签发证书的有效期。访问次数和失败上报按小时汇总近 24 小时的数据，点上报数字可查看最近失败地址。

点击顶部日志图标可查看服务运行日志和请求日志。页面中每类日志保留本次启动以来最近 500 条，重启后清空，不包含在备份中。请求日志页面不展示查询串、请求头和请求体。

页面通过 HTTP 定时读取数据，未使用 WebSocket。总览、站点和 DNS 账号每 30 秒刷新，证书和日志每 5 秒刷新。切到后台时暂停，可在日志页单独关闭自动刷新。

## 本地试用

在项目目录执行以下命令。第一次运行需要先构建，以后只需启动。

```sh
./scripts/standalone-kiri.sh build
./scripts/standalone-kiri.sh up
./scripts/standalone-kiri.sh open
```

最后一条命令在 Mac 上打开管理页并自动填入初始化码，确认服务器公网 IP 并设置登录密码即可。关闭标签页后可再次运行这条命令。手动打开 [本机管理页](http://127.0.0.1:18080/) 时，可运行 `./scripts/standalone-kiri.sh code` 获取当前机器的初始化码。首次设置完成后初始化码失效。使用 `./scripts/standalone-kiri.sh stop` 停止，站点和账号仍保存在 Kiri 的 `leap-data` 卷中。

已有 Kiri 实例更新时，先运行 `./scripts/standalone-kiri.sh build`，再运行 `./scripts/standalone-kiri.sh update`。更新会重启服务并保留原数据卷，登录会话需重新建立。

本地预览只允许这台电脑访问，管理端口是 18080，站点 HTTP 和 HTTPS 端口分别是 18081 和 18443。没有配置站点时，普通 HTTP 请求会返回 404。本地预览已开启按需 HTTPS，仅在本机监听，公网证书验证需要域名已指向公网可达的 80/443 端口。DNS 账号会连接真实的服务商，保存并启用站点或点击同步会修改对应域名的记录。仅体验页面时，请不要把正在使用的域名指向本机。

## 从源码构建

安装 go.mod 指定的 Go 版本和 Node.js 24，在项目目录执行以下命令。构建脚本会先打包管理页面，再把静态资源嵌入二进制。

```sh
npm --prefix frontend ci
./scripts/build.sh
./bin/leap --version
go test ./...
node scripts/test-redirect.mjs
```

执行 `./scripts/release.sh` 可以在 `dist/` 目录生成两个 Linux 二进制和校验文件。

## 发布流程

[GitHub Actions](https://github.com/ai-ops-om/leap/actions/workflows/release.yml) 在向 main 推送、提交合并请求或手动运行时执行测试并上传 `leap-linux` 制品，保留 14 天。发布正式版本时，在已通过检查的提交上创建并推送新的版本标签，例如 `git tag v0.2.0` 和 `git push origin v0.2.0`。流水线校验制品后，将两个可执行文件与 SHA256SUMS 上传到 GitHub Releases。
