<div align="center">

<img src="desktop/icons/app.svg" width="96" alt="泊口 BerthPort">

# 泊口 · BerthPort

把代理节点“停泊”到本地端口

[![Release](https://img.shields.io/github/v/release/mir-xiong/BerthPort?include_prereleases&label=release)](https://github.com/mir-xiong/BerthPort/releases)
[![License](https://img.shields.io/github/license/mir-xiong/BerthPort)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.26+-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![mihomo](https://img.shields.io/badge/core-mihomo-7c3aed)](https://github.com/MetaCubeX/mihomo)

</div>

导入各种格式的代理节点，按节点或分组映射成本地 HTTP + SOCKS5 混合端口，其他程序填一个 `127.0.0.1:端口` 就能用。

单个可执行文件，内置 mihomo 内核和 Web 管理界面，开箱即用；也提供 macOS / Windows / Linux 桌面应用。

![端口管理](docs/images/ports.webp)

## 功能

- **导入节点**：分享链接、Clash / mihomo YAML、sing-box JSON，以及（多层）base64 订阅内容；按配置指纹自动去重
- **11 种协议**：Shadowsocks、ShadowsocksR、VMess、VLESS、Trojan、Hysteria、Hysteria2、TUIC、AnyTLS、SOCKS5、HTTP
- **订阅**：定时自动更新，新节点自动打上订阅标签
- **标签与分组**：节点可打多个标签；分组支持手动选择、自动测速、故障转移、负载均衡，可按标签 / 订阅 / 名称规则自动收集节点
- **端口映射**：节点或分组 → 本地混合端口（HTTP + SOCKS5），端口随机或手动指定；可选开放到局域网并设置用户名密码
- **双内核**：默认内置 mihomo，配置变更热重载；可切换为外部 sing-box
- **分享与导出**：复制原始链接、二维码分享，导出为分享链接 / base64 / Clash YAML
- **管理界面**：实时内核状态和日志、节点测速、42 套 [tweakcn](https://tweakcn.com) 主题、亮色 / 暗色模式
- **配置备份与同步**：在「设置 → 配置同步」连接 WebDAV，使用独立口令加密备份。支持手动恢复、定时合并与双向覆盖选择，冲突可以逐字段处理。
- **数据库**：SQLite（默认）、PostgreSQL、MySQL
- **桌面端**：基于 MyGo 的桌面应用（macOS / Windows / Linux），不开管理端口、无需登录，关闭窗口后缩到托盘继续提供代理端口，支持开机自启

## 界面预览

<table>
  <tr>
    <td width="50%"><img src="docs/images/nodes.webp" alt="节点列表"><p align="center">节点：协议、标签、延迟一目了然</p></td>
    <td width="50%"><img src="docs/images/import.webp" alt="导入节点"><p align="center">导入：自动识别格式，预览并标出重复节点</p></td>
  </tr>
  <tr>
    <td width="50%"><img src="docs/images/groups.webp" alt="分组"><p align="center">分组：自动测速、故障转移、负载均衡、手动选择</p></td>
    <td width="50%"><img src="docs/images/logs-dark.webp" alt="实时日志"><p align="center">日志：内核日志实时推送，按级别和关键字过滤</p></td>
  </tr>
</table>

**42 套主题，亮色 / 暗色随心切换**

![主题](docs/images/themes.webp)

<details>
<summary>设置页（暗色）</summary>

![设置](docs/images/settings-dark.webp)

</details>

## 下载

桌面端安装包在 [Releases](https://github.com/mir-xiong/BerthPort/releases) 下载：

| 系统 | 安装包 | 运行要求 |
|------|--------|----------|
| macOS | `.dmg`（Apple 芯片 / Intel） | macOS 12+ |
| Windows | `*-setup-*.exe`（x64 / arm64） | Windows 10/11，需 WebView2 Runtime |
| Linux | `.deb` / `.rpm` / `.tar.gz`（x64 / arm64） | WebKitGTK 4.1，托盘需 `libayatana-appindicator3` |

> 安装包暂未签名：macOS 首次打开请右键 → 打开；Windows 出现 SmartScreen 提示时选择“仍要运行”。

## 社区

- [LINUX DO - 新的理想型社区](https://linux.do/)
- [NodeLoc](https://www.nodeloc.com/)
- [V2EX](https://www.v2ex.com/)

## 快速开始

### Docker Compose

```bash
cd deploy
cp .env.example .env
# 编辑 .env，至少设置 BERTHPORT_ADMIN_PASSWORD
# 默认拉取 GitHub Container Registry 中的多架构镜像
docker compose pull
docker compose up -d
```

打开 `http://<服务器地址>:8686`，用设置的密码登录。节点代理端口默认使用 20000-20099 段，可在 `deploy/.env` 中修改。

首次发布后，如果 GitHub Packages 中的 `BerthPort` 镜像仍是私有的，需要在仓库的 **Packages → BerthPort → Package settings** 中将可见性改为 **Public**，公开镜像才可以免登录拉取。镜像尚未发布时，直接执行 `docker compose up -d --build` 即可本地构建。需要本地编译时也使用这个命令，它会复用同一份 Compose 配置。

### Docker 镜像

GitHub Actions 会在推送版本 tag（例如 `v0.4.0`）时自动构建 `linux/amd64` 和 `linux/arm64` 镜像，并发布到 [GitHub Container Registry](https://github.com/mir-xiong/BerthPort/pkgs/container/berthport)：

```bash
docker pull ghcr.io/mir-xiong/berthport:latest
docker pull ghcr.io/mir-xiong/berthport:0.4.0
```

版本 tag 会生成 `v0.4.0`、`0.4.0`、`0.4`、`0` 和 `latest`（稳定版本）等标签。带 `-beta.1` 等预发布后缀的 tag 不会覆盖 `latest`。也可以在 **Actions → Container Image → Run workflow** 手动发布指定标签。镜像发布只需要工作流自带的 `GITHUB_TOKEN`，不需要额外创建 Registry 密钥。

### 直接运行

需要 Go 1.26+、Node.js 24+、pnpm 10+。

```bash
make install
make build
./bin/berthport
```

打开 `http://127.0.0.1:8686`。数据默认保存在当前目录的 `data/` 下。

## 配置

在项目根目录（或可执行文件旁）创建 `.env`，模板见 [`.env.example`](.env.example)：

```bash
cp .env.example .env
```

| 配置项 | 默认值 | 说明 |
|--------|--------|------|
| `BERTHPORT_HOST` | `127.0.0.1` | 管理后台监听地址，改为 `0.0.0.0` 时必须设置管理员密码 |
| `BERTHPORT_PORT` | `8686` | 管理后台端口 |
| `FRONTEND_PORT` | `5173` | 开发时前端服务器端口 |
| `BERTHPORT_DATA_DIR` | `./data` | 数据目录 |
| `BERTHPORT_DB_TYPE` | `sqlite` | `sqlite` / `postgres` / `mysql` |
| `BERTHPORT_DB_DSN` | `<数据目录>/berthport.db` | 数据库连接串 |
| `BERTHPORT_ADMIN_PASSWORD` | 无 | 首次启动时设置管理员密码 |

优先级：环境变量 > `.env` > 默认值。也可以用 `./bin/berthport -config /path/to/xxx.env` 指定配置文件。完整配置项见 [功能说明](docs/功能说明.md)。

### 桌面端

需要 Go 1.27+、Node.js + pnpm，以及 MyGo 命令行工具：

```bash
go install github.com/egoist/mygo/cmd/mygo@latest
make desktop-build
```

产物在 `desktop/build/`（macOS 为 `.app` 和 `.dmg`）。开发时用 `make desktop-dev`。

桌面版默认在后台检查更新。也可以从托盘或「设置 → 桌面端」手动检查，查看发布说明并选择安装、稍后提醒或跳过当前版本。选择重启后，代理连接会短暂中断。通过系统包管理器安装到只读目录的用户可从设置打开版本下载页。`v0.2.0` 及更早版本的用户需要先手动安装一次带更新器的版本。

**维护者换机**：另外复制项目内的 `desktop/update-keys/mygo-update.key`（更新签名私钥），放回新电脑项目的同一路径；`mygo-update.pub`（公钥）随 Git 同步。私钥已被 Git 忽略，请另存一份备份，并沿用同一密钥对。普通用户及日常开发无需私钥。

首次发布带更新器的版本前，在 GitHub 仓库的 **Settings → Secrets and variables → Actions → Secrets** 创建 `MYGO_UPDATER_PRIVATE_KEY`，值为该私钥文件的内容。此后构建会生成每个平台的签名更新包和更新清单，桌面端用内置公钥验证后安装。

发布新版本时推送 tag，GitHub Actions 会构建三个平台的安装包并发布到 Release，版本号与 tag 一致，发布说明根据上一个版本以来的提交信息自动生成：

```bash
git tag v0.2.0
git push origin v0.2.0
```

## 开发

```bash
# 安装前后端依赖
make install
# 同时启动后端和前端开发服务器，Ctrl+C 一起退出
make dev
# 运行后端测试
make test
# 构建包含前端页面的单个可执行文件 bin/berthport
make build
```

`make dev` 后打开 `http://127.0.0.1:5173`。后端首次编译（含 mihomo 内核）需要 1~3 分钟，期间页面会显示等待并自动重试。

| 目录 | 内容 |
|------|------|
| `backend/` | Go 后端：Gin + GORM，`internal/parser` 节点解析、`internal/core` 内核管理、`internal/service` 业务逻辑 |
| `frontend/` | React 19 + Vite + TypeScript + Tailwind CSS + shadcn/ui |
| `deploy/` | Dockerfile 与 docker compose 部署文件 |
| `desktop/` | MyGo 桌面端，进程内启动 `backend/app` |
| `docs/` | 架构说明、功能说明、需求文档、截图（`images/`） |

## 文档

- [功能说明](docs/功能说明.md)：已实现的功能、接口、配置项、部署说明
- [架构说明](docs/架构说明.md)：技术栈、核心设计、数据库与 API 设计
- [产品需求文档](docs/产品需求文档-PRD.md)

## 致谢

- [mihomo](https://github.com/MetaCubeX/mihomo)：内置代理内核（GPL-3.0）
- [sing-box](https://github.com/SagerNet/sing-box)：可选外部内核
- [tweakcn](https://github.com/jnsahaj/tweakcn)：界面主题预设（Apache-2.0）
- [MyGo](https://github.com/egoist/mygo)：桌面端框架
- [shadcn/ui](https://ui.shadcn.com)：界面组件

## 许可证

[GPL-3.0](LICENSE)
