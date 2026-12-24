<div align="center">

# dclash-tui

**专为无桌面 Linux / CentOS 7 服务器打造的单二进制代理管理套件**

后台高可靠守护进程 · 现代 Bubble Tea 终端图形界面 · 全量脚本化 CLI · 独立低权限 Mihomo 内核

[![Go](https://img.shields.io/badge/Go-1.24%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Build](https://img.shields.io/badge/Build-CGO__ENABLED%3D0%20Static-2ea44f)](#-从源码构建与测试)
[![OS](https://img.shields.io/badge/CentOS%207%2B-Kernel%203.10%2B-932279?logo=centos&logoColor=white)](#-核心特性)
[![Core](https://img.shields.io/badge/Core-Mihomo%20(Clash%20Meta)-3B82F6)](https://github.com/MetaCubeX/mihomo)
[![TUI](https://img.shields.io/badge/TUI-Bubble%20Tea-FF69B4)](https://github.com/charmbracelet/bubbletea)

[核心特性](#-核心特性) · [界面预览](#-终端图形界面预览) · [架构设计](#-架构设计) · [快速部署](#-快速部署) · [使用指南](#-使用指南) · [安全模型](#-安全模型与权限分层) · [常见问题](#-常见问题-faq)

</div>

---

## ✨ 为什么做 dclash-tui？

在无图形界面的 **CentOS 7（Linux 3.10 / glibc 2.17 / systemd 219）** 运维或生产服务器上，配置代理往往面临三大痛点：

1. **命令行拉包慢 / 失败**：`curl`、`git`、`yum`、`pip`、`go get` 手动折腾环境变量繁琐且易污染全局配置；
2. **Docker 拉镜像受限**：手动维护 `docker.service.d` 容易出错，粗暴重启 `dockerd` 更可能意外中断线上运行中的容器；
3. **整机透明代理风险高**：CentOS 7 3.10 内核缺少 `nftables` / `eBPF`、`AmbientCapabilities`，直接套用 `TUN` 方案极易导致路由环路或直接把 SSH 锁死在外面。

**`dclash-tui`** 吸收了 `WangZhongDian/mihomo-tui` 的服务器守护进程与安全护栏思路，结合 `boomyao/clash-cli` 的现代 Bubble Tea 终端交互体验，做成了一套**零外部依赖、单文件分发、可长期自主维护升级**的服务器级代理工具。

> [!TIP]
> 无需 Linux 环境即可在本机体验完整 8 页终端图形界面与二次确认弹窗：
> ```bash
> go run ./cmd/dclash --mock
> ```

---

## 🚀 核心特性

| 能力维度 | 核心实现 |
| :--- | :--- |
| **CentOS 7 一等公民** | `CGO_ENABLED=0` 纯静态 ELF 二进制（支持 `linux/amd64`、`linux/arm64`），零 `glibc` 依赖，兼容 `kernel 3.10` + `systemd 219` + legacy `iptables` + `SELinux` (`restorecon`) |
| **三态路由模式秒切** | 支持 **`规则 (rule)` / `全局 (global)` / `直连 (direct)`** 一键切换并持久化，命令行 / Docker / 透明代理三大场景同步生效 |
| **命令行拉包代理** | 托管 `/etc/profile.d/dclash-proxy.sh`、当前终端 `eval` 即时生效、`/etc/yum.conf` 严格定界标记块（自动备份原文件、保留权限、冲突检测）、`git --system` 代理（拒绝覆盖已有用户配置） |
| **Docker 拉镜像代理** | 仅管理 `/etc/systemd/system/docker.service.d/dclash-proxy.conf`（不污染 `~/.docker/config.json` 与 `daemon.json`），实时检测运行中容器数与 `live-restore`，**TUI 二次确认后才重启 `dockerd`** |
| **CentOS 7 整机透明代理** | 默认 `iptables REDIRECT`（本机 OUTPUT TCP + DNS 53 劫持）+ `--uid-owner dclash` 零回环 + SSH 防锁死 + `! -d 198.18.0.0/15` 保护 `git@github.com` + **30 秒看门狗自动回滚** + **Mihomo 崩溃 Fail-Open** + **开机就绪自恢复** + **30 秒 firewalld 漂移自愈** |
| **内网 DNS 与白名单联动** | 不改写 `/etc/resolv.conf`，动态读取宿主机 VPC/内网 DNS 与 `search` 域保留直连；`env` / `docker` 的 `no_proxy` 自动联动写入 Mihomo 直连规则、`fake-ip-filter` 与透明代理绕过列表 |
| **订阅与离线冷启动** | 兼容轻梭（VPNSH）及标准 Clash/Mihomo YAML 订阅，解析 `Subscription-Userinfo` 流量/到期，`mihomo -t` 校验 + LKG 自动回滚；支持 `STANDBY` 待命安装、镜像加速与全离线包导入内核/GeoData |
| **最小权限安全分层** | Unix Socket (`/run/dclash/dclash.sock`) 基于 Linux `SO_PEERCRED` 鉴权：`dclash-ops` 普通运维组只读 + 切节点/测速/切模式，宿主机改动与特权操作强制 `root` |

---

## 🖥 终端图形界面预览

支持全键盘操作（方向键 + Vim `j/k/h/l` + 数字键 `1`–`8`）与鼠标点击，适配 SSH / `tmux` / `screen` 及最小 `80×24` 窄屏终端。退出界面（`q` / `Ctrl+C`）**不会停止后台守护进程与代理连接**。

```text
 dclash v0.1.0 | CentOS Linux 7 (3.10.0-1160.el7.x86_64) [规则] | ↑ 1.2 MB/s ↓ 8.4 MB/s
 [1]概览  [2]节点  [3]订阅  [4]代理模式  [5]连接  [6]日志  [7]体检  [8]设置
╭─ 概览 · 运行状态 ─────────────────────╮╭─ 三大代理模式与路由 ─────────────────────╮
│ 内核: ● 运行中 v1.19.1                ││ 路由模式 [m]: [规则]  (规则/全局/直连)    │
│ 端口: mixed :7890 | redir :7893       ││ [✓] 命令行代理 [E]: profile=true yum=true │
│ 订阅: 轻梭主线订阅 (12 节点)          ││ [✓] Docker 拉镜像 [D]: 已生效 (容器:3)    │
│ 余量: 412.0 GB / 500.0 GB | 到期 2027 ││ [ ] 整机透明代理 [T]: 已关闭 (redirect)   │
│ 节点: Proxy -> 香港中转-美国原生       ││ 权限角色: admin                           │
│ 速率: ↑1.2 MB/s ↓8.4 MB/s             ││                                           │
│ 趋势: ▁▂▃▄▆█▇▅▃▂▁▂▃▅▆▄▂▁              ││                                           │
╰───────────────────────────────────────╯╰───────────────────────────────────────────╯
 [m]切模式 [E]命令行 [Y]yum [G]git [D]Docker [R]重启Docker [T]透明代理 [q]退出
```

内置两类生产级安全交互弹窗：
- **Docker 重启二次确认弹窗**：写入 `docker.service.d` drop-in 并 `daemon-reload` 后，展示当前运行中容器数量与 `live-restore` 状态，由运维显式确认 `[Y] 立即重启 dockerd` 或 `[N] 稍后手动重启`。
- **透明代理 30 秒防锁死倒计时弹窗**：下发 `DCLASH_*` iptables 规则后进入 30 秒倒计时；若 SSH 失联未确认，Daemon 自动清空规则恢复网络。

---

## 🏗 架构设计

```mermaid
flowchart TD
    UI["dclash TUI / CLI (SSH / 脚本 / Ansible)"]
    SOCK["Unix Socket: /run/dclash/dclash.sock<br/>0660 root:dclash-ops · SO_PEERCRED RBAC"]
    DAEMON["dclash daemon (systemd: dclashd.service · root)"]
    MIHOMO["mihomo 二进制 (低权限系统用户 dclash)<br/>mixed :7890 · redir :7893 · dns :1053 · ctrl 127.0.0.1:19090"]

    SHELL["命令行代理<br/>/etc/profile.d · yum · git"]
    DOCKER["Docker 拉镜像代理<br/>docker.service.d/dclash-proxy.conf"]
    TPROXY["整机透明代理<br/>iptables DCLASH_OUT / DCLASH_DNS<br/>30s 看门狗 · Fail-Open · 漂移自愈"]

    UI --> SOCK --> DAEMON
    DAEMON -->|"进程托管 + REST/WS 反代 (Bearer Secret)"| MIHOMO
    DAEMON --> SHELL
    DAEMON --> DOCKER
    DAEMON --> TPROXY
```

### 透明代理生命周期保护机制

- **防回环**：`mihomo` 强制以非 root 系统用户 `dclash` 运行（若用户缺失拒绝回退为 `root`），`DCLASH_OUT` 与 `DCLASH_DNS` 首条规则即 `-m owner --uid-owner <dclash_uid> -j RETURN`。
- **SSH 防锁死 + `git@github.com` 兼容**：自动解析 `/etc/ssh/sshd_config` 监听端口保护入站回包（`--sport`）与本次操作来源 IP；出站 SSH 绕过强制附带 `! -d 198.18.0.0/15`，确保直连 IP 的 SSH 绕过代理、而域名形式的 `git clone git@github.com:...` 正常进入 Mihomo 分流，绝不黑洞。
- **Fail-Open 崩溃保护**：透明代理处于 `ACTIVE` 状态时，若 Mihomo 进程意外崩溃，Daemon 立即切换至 `SUSPENDED_FAIL_OPEN` 并清空 `DCLASH_*` 规则保底不断网；内核恢复健康后自动重新挂载。
- **开机自恢复与停机兜底**：`dclashd.service` 配置 `ExecStopPost=/usr/local/bin/dclash daemon cleanup-net`；重启后若持久化透明代理已启用，先等 Mihomo 就绪再自动挂回规则，未就绪则保持 `SUSPENDED_FAIL_OPEN`。

---

## 📦 快速部署

### 方式一：在线 / 镜像源一键安装（推荐）

先在本机构建或在 Release 获取 `dclash-linux-amd64`，与 `scripts/install.sh` 一同上传到 CentOS 7：

```bash
# 使用 GitHub 加速镜像自动下载 Mihomo 内核与 GeoIP/GeoSite
sudo bash scripts/install.sh --download --mirror https://gh-proxy.org/
```

### 方式二：纯内网 / 无代理 CentOS 7 离线一键包

在有网机器打包自包含离线包（内含 `dclash`、`mihomo.gz`、`geoip.metadb`、`geosite.dat`、`install.sh`）：

```bash
make release-bundle ARCH=amd64 \
  MIHOMO_GZ=/path/to/mihomo-linux-amd64-compatible-v1.19.x.gz \
  GEOIP=/path/to/geoip.metadb \
  GEOSITE=/path/to/geosite.dat
```

将 `dist/dclash-*-linux-amd64.tar.gz` 上传至目标 CentOS 7 解压并安装：

```bash
tar -xzf dclash-*-linux-amd64.tar.gz
sudo bash install.sh
```

> [!NOTE]
> 也可以先执行 `sudo dclash install` 以 **待命态（STANDBY）** 安装并启动 `dclashd`，稍后再分别离线导入内核与 GeoData：
> ```bash
> sudo dclash kernel import ./mihomo-linux-amd64-compatible.gz --use
> sudo dclash geodata import --bundle ./geodata-bundle.tar.gz
> ```

### 方式三：导入订阅并启用代理

```bash
# 1. 导入 Clash / 轻梭（VPNSH）YAML 订阅并校验激活
sudo dclash sub add "https://your-panel/sub/token" --name main --use

# 2. 启动终端图形界面管理全部功能
sudo dclash

# 3. 执行一键全面体检（验证内核、DNS、SSH 防锁死、Docker 与外网连通性）
dclash doctor
```

---

## 📖 使用指南

### TUI 快捷键一览

| 快捷键 | 作用 |
| :--- | :--- |
| `1`–`8` / `Tab` / `Shift+Tab` / 鼠标点击 | 切换 8 个标签页（概览 / 节点 / 订阅 / 代理模式 / 连接 / 日志 / 体检 / 设置） |
| `m` | 全局循环切换路由模式：**`[规则]` → `[全局]` → `[直连]`** |
| `E` / `Y` / `G` | 开关命令行 Profile / `yum` / `git` 代理（概览与代理模式页） |
| `D` / `R` | 开关 Docker 拉镜像代理 / 打开 `dockerd` 二次确认重启弹窗 |
| `T` | 开启整机透明代理（弹出 30 秒倒计时确认窗）或关闭透明代理 |
| `n` / `N` | 在代理模式页添加命令行 `no_proxy` / Docker 私有仓库 `NO_PROXY`（自动全模式联动） |
| `j` / `k` / `h` / `l` / `Enter` | 列表上下选择、策略组左右切换、确认选中 |
| `t` / `s` | 节点页测速 / 按延迟排序 |
| `a` / `u` / `b` / `d` | 订阅页添加 URL / 刷新订阅 / 回滚 LKG / 删除未激活订阅 |
| `c` / `U` / `i` / `b` / `g` / `o` | 设置页检查内核更新 / 一键安装升级内核 / 离线导入 / 回滚 / 更新 GeoData / `$EDITOR` 编辑 `override.yaml` |
| `q` / `Ctrl+C` | 退出终端界面（后台 `dclashd` 与代理服务持续运行） |

### CLI 命令速查（适合脚本与 Ansible 批量运维）

<details>
<summary><b>展开查看完整 CLI 命令清单</b></summary>

```bash
# 状态与路由模式
dclash status [--json]
dclash mode [rule|global|direct]
dclash version [--json]

# 订阅管理（支持 URL / 本地文件 / stdin）
sudo dclash sub add "<url>" --name main --use
sudo dclash sub import ./sub.yaml --name local --use
dclash sub list
dclash sub update [id]
sudo dclash sub use <id>
sudo dclash sub rollback
sudo dclash sub rm <id>

# 策略组与节点控制
dclash node groups
dclash node list Proxy
dclash node select Proxy "香港中转-美国原生"
dclash node test "香港中转-美国原生"

# 命令行拉包代理
sudo dclash env on [--yum] [--git]
sudo dclash env off
dclash env status
eval "$(dclash env shell-on)"      # 仅当前终端立即生效
eval "$(dclash env shell-off)"     # 清理当前终端变量
sudo dclash env no-proxy add mirrors.cloud.aliyuncs.com
sudo dclash env no-proxy rm mirrors.cloud.aliyuncs.com
dclash env no-proxy list

# Docker 拉镜像代理（docker pull）
sudo dclash docker on              # 仅写 drop-in + daemon-reload，提示运行容器数
sudo dclash docker on --restart    # 写入后立即重启 dockerd
sudo dclash docker restart         # 手动确认重启 dockerd 并校验环境变量已生效
sudo dclash docker off
dclash docker status
sudo dclash docker no-proxy add harbor.internal.com

# 整机透明代理（本机 OUTPUT）
sudo dclash tproxy on              # 30 秒交互倒计时确认防锁死
sudo dclash tproxy on --engine redirect|tproxy|tun [--no-confirm]
sudo dclash tproxy confirm [txn-id]
sudo dclash tproxy off
dclash tproxy status
dclash tproxy rules

# 内核、GeoData 与本地覆写
dclash kernel list
dclash kernel check [--mirror https://gh-proxy.org/]
sudo dclash kernel install                     # 一键安装最新内核并自动补齐 GeoIP/GeoSite（支持无守护进程本地安装）
sudo dclash kernel install --version v1.19.1 --mirror https://gh-proxy.org/
sudo dclash kernel upgrade [--with-geodata] [--force]   # 一键升级最新版，失败自动健康检查并回滚旧版
sudo dclash kernel import ./mihomo.gz --use
sudo dclash kernel use <version>
sudo dclash kernel rollback
sudo dclash kernel rm <old-version>
dclash geodata status
sudo dclash geodata import --bundle ./geodata-bundle.tar.gz
sudo dclash geodata update
dclash override show
dclash override validate
sudo dclash override edit

# 诊断、操作员授权与安装卸载
dclash doctor [--json]
dclash operator list
sudo dclash operator grant <username>
sudo dclash operator revoke <username>
sudo dclash install [--mihomo-file <p>] [--bundle <tar.gz>] [--download] [--mirror <url>]
sudo dclash uninstall [--purge]
```

</details>

---

## 🔒 安全模型与权限分层

### 两级 Unix Socket RBAC（`SO_PEERCRED`）

| 角色 | 身份判定 | 允许的操作 |
| :--- | :--- | :--- |
| **操作员 (`operator`)** | Linux `dclash-ops` 用户组成员 | 查看全部状态/节点/订阅/连接/日志/体检；切换节点；切换路由模式（`rule`/`global`/`direct`）；延迟测速；刷新已有订阅；关闭活跃连接；获取当前会话 `eval` 命令 |
| **管理员 (`admin`)** | `root`（`peer UID == 0`，即 `sudo dclash`） | 全部操作，包括开关命令行/Docker/透明代理、增删订阅、导入/切换内核与 GeoData、编辑 `override.yaml`、修改端口设置及 `operator grant/revoke` |

> [!IMPORTANT]
> - 外部 `mihomo` 始终以无登录 shell 的低权限系统用户 `dclash` 运行；Controller API 仅监听 `127.0.0.1:19090` 并自动生成随机 48 位十六进制 Bearer Secret，绝不对外暴露。
> - 卸载时执行 `sudo dclash uninstall` 会自动撤销所有 `DCLASH_*` iptables 链、删除受管 `profile.d`、恢复 `/etc/yum.conf` 标记块并移除 Docker drop-in，确保宿主机干干净净。

---

## 📂 文件系统布局与默认端口

| 端口 / 路径 | 说明 | 权限 |
| :--- | :--- | :--- |
| `127.0.0.1:7890` | HTTP / SOCKS5 混合代理端口（`mixed-port`） | 受控（默认仅本机） |
| `127.0.0.1:7893` / `7894` | 透明代理 `redir-port` / 可选 `tproxy-port` | 仅本机 |
| `127.0.0.1:1053` | Mihomo `fake-ip` DNS 监听端口 | 仅本机 |
| `127.0.0.1:19090` | Mihomo 内部 Controller（避开 `9090` 冲突） | Bearer Secret |
| `/usr/local/bin/dclash` | 主程序单二进制 | `0755 root:root` |
| `/etc/dclash/config.yaml` / `override.yaml` | 主配置与最高优先级本地覆写 | `0640 root:dclash-ops` |
| `/var/lib/dclash/mihomo/` | 运行期配置、`last-good` 备份与 GeoData | `0750 dclash:dclash` |
| `/var/lib/dclash/kernels/` | 多版本 Mihomo 二进制与 `current`/`previous` 软链 | `0755 root:root` |
| `/var/lib/dclash/backups/` | 首次修改系统文件前的原始备份（如 `yum.conf.orig`） | `0600 root:root` |
| `/run/dclash/dclash.sock` | Daemon IPC Unix Socket | `0660 root:dclash-ops` |
| `/etc/profile.d/dclash-proxy.sh` | 受管命令行全局代理（关闭即删） | `0644 root:root` |
| `/etc/systemd/system/docker.service.d/dclash-proxy.conf` | 受管 Docker 拉镜像代理 drop-in（关闭即删） | `0644 root:root` |

---

## ❓ 常见问题 (FAQ)

<details>
<summary><b>1. CentOS 7（内核 3.10）上应该选哪种透明代理引擎？</b></summary>

强烈保持默认的 **`redirect`** 引擎。它在 CentOS 7 3.10 上零额外内核能力依赖、与 legacy `iptables` 100% 兼容，配合 `DCLASH_DNS` 实现本机 TCP + DNS 透明分流，且不会与 `docker0` 网桥或 `git@github.com` 冲突。仅当明确需要本机 UDP 透明代理时再切换 `--engine tproxy`（需 `libcap`/`setcap`）；`--engine tun`（`gvisor`）建议仅用于内核 ≥ 4.19 的机器。
</details>

<details>
<summary><b>2. 开启透明代理会不会把 SSH 踢断或让公司内网域名解析失败？</b></summary>

不会。① 开启前自动解析 `/etc/ssh/sshd_config` 所有端口与当前 `SSH_CONNECTION` 客户端 IP 放行，并启动 **30 秒倒计时看门狗**，超时未确认自动回滚；② 不修改 `/etc/resolv.conf`，动态继承其中的 VPC/内网 DNS 与 `search` 域并写入 `nameserver-policy` 与 `fake-ip-filter`，确保阿里云/腾讯云内网与企业私域正常解析。
</details>

<details>
<summary><b>3. 配置了 Docker 私有仓库白名单后，同时开启透明代理会被劫持吗？</b></summary>

不会。通过 `dclash docker no-proxy add harbor.internal.com` 或 `dclash env no-proxy add ...` 添加的白名单会自动统一联动到 Mihomo 的置顶 `DIRECT` 规则、`fake-ip-filter` 以及 `DCLASH_OUT` 绕过列表，一处配置全模式一致直连。
</details>

<details>
<summary><b>4. 为什么我导入订阅时提示需要 Clash/Mihomo YAML？</b></summary>

`dclash-tui` v1 专注标准 Clash/Mihomo YAML 订阅（使用 `User-Agent: clash-verge/v2.0.0`，与轻梭 VPNSH 及主流面板完全兼容），自动拒绝 HTML 登录错误页或原始 Base64 节点列表，防止脏数据覆盖正在运行的配置。
</details>

---

## 🛠 从源码构建与多平台发布

### 本地构建与打包

```bash
# 运行完整静态分析、竞态测试与跨平台 vet
make check

# 仅编译 CentOS 7 / Linux 静态单二进制（零 glibc 依赖）
make build-linux-amd64
make build-linux-arm64

# 一键编译并打包全 8 个平台（Linux/macOS/Windows）并生成 SHA256SUMS.txt
make package-all

# 查看所有可用构建目标
make help
```

支持的构建平台矩阵：`linux/amd64`、`linux/arm64`、`linux/386`、`linux/armv7`、`darwin/amd64`、`darwin/arm64`、`windows/amd64`、`windows/arm64`。

### GitHub Actions 自动发布

仓库已内置 [ci.yml](.github/workflows/ci.yml) 与 [release.yml](.github/workflows/release.yml)：
- 每次推送到 `main` 或提 PR 自动运行 `go test -race`、脚本校验及 8 平台交叉构建（强制校验 Linux 产物为 `statically linked`）。
- 推送语义化版本标签即可自动发布全平台压缩包、`SHA256SUMS.txt` 以及内置 Mihomo + GeoData 的 CentOS 7 全离线包：
  ```bash
  git tag v0.1.0
  git push origin v0.1.0
  ```
- 也可在 GitHub 仓库 **Actions → Release → Run workflow** 中手动指定版本号触发发布。

---

## 🙏 致谢

- [MetaCubeX/mihomo](https://github.com/MetaCubeX/mihomo) — 强大的代理内核
- [charmbracelet/bubbletea](https://github.com/charmbracelet/bubbletea) & [lipgloss](https://github.com/charmbracelet/lipgloss) — 优雅的 Go 终端 UI 框架
- [boomyao/clash-cli](https://github.com/boomyao/clash-cli) & [WangZhongDian/mihomo-tui](https://github.com/WangZhongDian/mihomo-tui) — 设计灵感与参考
