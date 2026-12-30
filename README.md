<div align="center">

# HnieOJ Server

**轻量单机 Go 在线评测后端 —— 单二进制托管 Web/API、SQLite 持久评测队列与 go-judge 安全沙箱**

<p>
  <a href="https://github.com/haoran37/HnieOJ-backend/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/haoran37/HnieOJ-backend/ci.yml?branch=master&amp;style=flat-square&amp;label=CI" alt="CI"></a>
  <img src="https://img.shields.io/badge/version-0.x_dev-e5a12b?style=flat-square" alt="0.x 开发中">
  <img src="https://img.shields.io/badge/Go-1.27-00add8?style=flat-square" alt="Go 1.27">
  <img src="https://img.shields.io/badge/SQLite-3_(WAL)-346789?style=flat-square" alt="SQLite 3 WAL">
  <img src="https://img.shields.io/badge/go--judge-1.14.2-6256b8?style=flat-square" alt="go-judge 1.14.2">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-3977c3?style=flat-square" alt="MIT License"></a>
</p>

<p>
  <a href="#系统架构与评测流程">架构与流程</a> ·
  <a href="#核心能力与评测规格">核心能力</a> ·
  <a href="#运维界面预览">运维预览</a> ·
  <a href="#快速开始">快速开始</a> ·
  <a href="#环境变量配置">环境变量</a> ·
  <a href="docs/deployment.md">运维手册</a> ·
  <a href="https://github.com/haoran37/HnieOJ">前端项目</a>
</p>

</div>

![运维仪表盘中的待评测队列、提交趋势和服务器资源](docs/images/dashboard.png)

HnieOJ Server 可直接部署在单台 Linux 主机上。单个零 CGO Go 进程同时托管构建后的前端静态资源与 REST/SSE API；SQLite 3（WAL 模式，Schema v25）保存业务数据与持久化评测队列；题面图片与隐藏测试点存放在本地 `data/` 目录。**无需额外部署 MySQL、Redis 或独立消息队列。**

> [!NOTE]
> 当前处于 **0.x 预发布准备阶段**，已完成核心教学、训练、竞赛、评分与贡献计算及站内赛后查重（JPlag）实现，待完成压力测试后打 Tag 发布。文中截图来自隔离演示环境——判题机离线时仍可正常浏览与管理题库，待评测任务会在判题机恢复后自动继续处理。

## 系统架构与评测流程

```mermaid
flowchart LR
  Browser["浏览器 / Vue 3 SPA"] --> Server["HnieOJ Go Server\n静态托管 · REST/SSE API · RBAC"]
  Server --> DB["SQLite 3 (WAL)\n业务数据与持久评测队列"]
  Server --> FS["本地 data/ 目录\n题面图片 · 隐藏测试点"]
  Server --> Sandbox["go-judge 沙箱\n127.0.0.1:5050 · cgroup/namespace"]
  Systemd["systemd 控制单元\nhnieoj-control.path"] -.-> Sandbox
```

1. **接收提交与权限校验**：检查题目可见性、课程班级或比赛资格及提交频率限制，将提交写入 SQLite 持久队列；服务重启后可继续消费未完成任务。
2. **沙箱隔离编译运行**：后端将编译与运行任务提交至 [go-judge](https://github.com/criyle/go-judge) 沙箱，支持普通评测、特殊判题与交互题；耗时与内存统计仅计入选手进程。
3. **结果落库、重判与导出**：实时写入评测结果与测试点详情；支持学生查看记录、教师按班级导出 Excel 成绩单、管理员按题/提交/活动批量重判并核对结果变化。

## 核心能力与评测规格

### 支持语言与工具链

实际可用语言取决于服务器安装的编译/解释器工具链（见 `internal/judge/runner.go`）：

| 语言 | 编译命令 | 运行命令 |
| --- | --- | --- |
| C (C11) | `gcc -O2 -std=c11 main.c -o main -lm` | `./main` |
| C++ (C++17) | `g++ -O2 -std=c++17 main.cpp -o main -lm` | `./main` |
| Python 3 | —（解释执行） | `python3 main.py` |
| Java (JDK 17) | `javac -encoding UTF-8 Main.java && jar c *.class > Main.jar` | `java -cp Main.jar Main` |
| Go | `CGO_ENABLED=0 go build -o main main.go` | `./main` |

### 评测与题库能力

- **判题模式**：支持普通判题、特殊判题（SPJ）与交互判题（`hnieoj-result-json-v1` JSON 结果协议），同时兼容 ACM 与 OI 两种计分规则。
- **题包与测试数据**：单题与批量导入导出统一使用 ZIP（含题面、图片与隐藏测试点），兼容历史 JSON 导入；隐藏测试点支持同名 `.in` / `.out` 文件，每题 **1–200 组**，单文件 ≤ **16 MiB**，单题合计 ≤ **128 MiB**，批量题包测试数据 ≤ **256 MiB**。
- **重判与核对**：支持按题目、提交编号或活动批量创建重判任务，分页追踪待评、结果变化、未变化及已被替代的记录。

### 安全与权限治理

- **6 级角色权限**：游客、学生、助教、教师、管理员、超级管理员；班级作业管理、提交源码查看与教师统计均按已分配班级强制隔离。
- **会话与防护**：`HttpOnly` + `SameSite=Lax` 会话 Cookie、写请求 `X-OJ-Request: 1` CSRF 校验、按角色配置空闲超时与最长登录有效期、单设备与强制下线控制。
- **比赛与网络控制**：支持全站「比赛模式」与本场专属比赛账号（赛后自动失效）、IP 白名单与 `OJ_INTRANET_CIDRS` 仅内网访问控制（支持受信代理链 `OJ_TRUSTED_PROXY_CIDRS`）。
- **邮件与审计**：超级管理员可按需配置 SMTP 并开关邮箱验证与找回密码；关键管理操作（审批、权限变更、题库修改、发布下线、IP 限制等）完整写入审计日志。

## 运维界面预览

| 系统状态与存储空间 | 隐藏测试文件管理 |
| :---: | :---: |
| [![判题机、CPU、内存和磁盘](docs/images/status.png)](docs/images/status.png) | [![按文件管理输入与输出](docs/images/files.png)](docs/images/files.png) |

## 快速开始

### 本地开发与试用

环境要求：**Go 1.27.5**、**Node.js 24**、**pnpm 10.28.2**（若仅开发后端 API，可跳过前端构建）。

```sh
git clone https://github.com/haoran37/HnieOJ-backend.git backend
git clone https://github.com/haoran37/HnieOJ.git frontend
cd frontend
pnpm install --frozen-lockfile
pnpm build
cd ../backend
go run .
```

服务默认监听 `http://127.0.0.1:8080`，可通过 `http://127.0.0.1:8080/api/health` 检查健康状态。首次启动会自动初始化 SQLite 数据库、三道示例题（`P1001`–`P1003`）与 `admin` 账号；初始密码写入 `data/initial-password.txt`，登录后请立即修改密码并删除该文件。

### Linux 单机生产部署速览

已在 **Ubuntu 24.04 x86-64 + systemd + cgroup v2** 环境完成联调。在构建机编译静态二进制：

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o hnieoj .
```

随后将 `hnieoj` 与 `deploy/` 上传至服务器 `/opt/hnieoj/`，将前端 `dist/` 内容部署至 `/opt/hnieoj/web/`，并安装语言工具链与系统服务：

```sh
cd /opt/hnieoj
apt-get install -y gcc g++ python3 golang-go openjdk-17-jdk-headless
sh deploy/install.sh
systemctl status hnieoj hnieoj-control.path
```

- **赛后查重（可选）** 在 Ubuntu 24.04 amd64 安装 apparmor 和 bubblewrap 后，新部署可用 `sudo sh deploy/install.sh --with-jplag`，已有后端用 `sudo bash deploy/jplag/setup.sh install hnieoj.service`。完成环境检查、站内 JDK 与 JAR 自检后再启用。详见[专用 Bubblewrap 与 AppArmor 安装、升级及回退](docs/jplag-sandbox.md)。
- **判题机安装**：在后台「系统管理 → 判题机管理」中下载并启动预设版本 `go-judge`（启动前自动校验 SHA-256），切勿将沙箱端口 `5050` 暴露到公网。
- **HTTPS 与代理**：面向用户部署时请在前端配置 HTTPS 反向代理并设置 `OJ_HTTPS=1`。
- **备份与升级**：操作前请先停止写入，并**完整备份 `data/` 目录（含 `oj.db`、图片与隐藏测试点）及 `site.env`**；仅备份 SQLite 文件会遗漏图片与测试数据。

完整步骤、容器限制说明及故障排查请查阅 [部署与运维手册](docs/deployment.md) 与 [数据迁移说明](MIGRATION.md)。

## 环境变量配置

| 变量 | 默认值 | 用途 |
| --- | --- | --- |
| `OJ_ADDR` | `127.0.0.1:8080` | HTTP 服务监听地址 |
| `OJ_WEB` | `../frontend/dist` | 已构建的前端静态资源目录 |
| `OJ_DATA` | `data` | SQLite、初始密码、判题机、图片与测试点根目录 |
| `OJ_REGISTRATION` | `open` | 注册策略（`closed` / `review` / `open`，后台保存值优先） |
| `OJ_ADMIN_PASSWORD` | 随机生成 | 首次初始化管理员密码（仅建议在隔离测试环境使用） |
| `OJ_HTTPS` | 未设置 | 设为 `1` 时为会话 Cookie 添加 `Secure` 标记 |
| `OJ_JUDGE_ADDR` | 未设置 | 外部 `go-judge` 地址（`主机:端口`）；设置后关闭本机安装与启停 |
| `OJ_JUDGE_TOKEN` | 未设置 | 连接已启用鉴权的外部 `go-judge` 令牌 |
| `OJ_JUDGE_AUTOSTART` | 开启 | 设为 `0` 时后端启动不自动拉起已安装的本机判题机 |
| `OJ_INTRANET_CIDRS` | 未设置 | 允许访问站点的内网 CIDR 列表（逗号分隔） |
| `OJ_TRUSTED_PROXY_CIDRS` | 未设置 | 受信反向代理 CIDR 列表（用于解析 `X-Forwarded-For`） |

## 项目目录结构

```text
backend/
├── main.go                    # 服务入口、路由分发、静态资源托管与安全响应头
├── account.go                 # 登录、注册、会话鉴权与邮箱校验
├── users_admin.go             # 后台用户管理、批量操作与权限分配
├── session_policy.go          # 按角色空闲超时与最长登录有效期策略
├── problems.go                # 题库读写、可见性与来源筛选
├── problem_import.go          # 题目 ZIP / JSON 导入导出
├── test_files.go              # 隐藏测试点上传、配对、预览与下载
├── activities.go              # 比赛、题单、作业公共逻辑
├── contest_*.go               # 比赛访问控制、专属账号、公告与成就
├── homework_scope.go          # 班级作业数据域隔离与权限校验
├── submissions.go / rejudge.go# 提交入队、评测状态流转与批量重判
├── content.go / notices.go    # 公告、讨论、投票与定向通知
├── sse.go                     # 实时通知 SSE 推送通道
├── dashboard.go / system.go   # 运维仪表盘统计、系统配置与审计日志
├── site_network.go            # 内网 CIDR、受信代理链与 IP 白名单匹配
├── schema.sql / migrate.go    # SQLite v25 基线结构与启动迁移
├── development_upgrade.go     # 历史开发库事务升级
├── internal/judge/            # go-judge 客户端、版本校验与启停管理
├── internal/similarity/       # 赛后查重（JPlag）沙箱调用与报告解析
├── deploy/                    # systemd 单元、install.sh、quick-install.sh、jplag/ 与冒烟脚本
└── docs/                      # 部署与运维手册、JPlag 沙箱说明、评分与查重接口速查及截图
```

## 开发测试与验证

```sh
go mod verify
go vet ./...
go test -count=1 -timeout 15m ./...
```

如需验证真实多语言编译、判题与重判流程，请在**全新隔离测试目录**中运行 `python3 deploy/smoke.py`（切勿指向在用站点或正式数据）。

## 相关仓库与文档

| 资源 | 说明 |
| --- | --- |
| [haoran37/HnieOJ](https://github.com/haoran37/HnieOJ) | 前端 Web 应用（Vue 3 + TypeScript + Naive UI） |
| [criyle/go-judge](https://github.com/criyle/go-judge) | 上游安全判题沙箱 |
| [docs/deployment.md](docs/deployment.md) | 完整 Linux 部署、一键安装脚本、判题机管理、HTTPS 与邮箱配置手册 |
| [docs/jplag-sandbox.md](docs/jplag-sandbox.md) | Ubuntu 24.04 站内 JPlag 查重沙箱部署、检查与回退说明 |
| [docs/rating-and-similarity.md](docs/rating-and-similarity.md) | 比赛计分、赛后查重与 JPlag 管理 API 速查 |
| [MIGRATION.md](MIGRATION.md) | 旧 Java 微服务业务核对表、验收清单与数据库升级说明 |
| [CONTRIBUTING.md](CONTRIBUTING.md) | 开发流程、代码规范与发版说明 |
| [SECURITY.md](SECURITY.md) | 私密安全漏洞反馈渠道 |

## 当前状态与路线图

- [x] 单机 Go + SQLite（v25）+ `go-judge` 完整闭环
- [x] 普通判题、特殊判题（SPJ）、交互判题与批量重判
- [x] 6 级 RBAC、班级数据域隔离、比赛模式、IP 白名单与审计日志
- [x] SMTP 邮箱验证、密码找回与 SSE 实时通知
- [x] 统一评分（Rating）、社区贡献（Contribution）与题难校准发布
- [x] 站内赛后查重（JPlag）管理、沙箱隔离与人工复核工作流
- [ ] FPS / QDUOJ / Hydro 题包格式导入兼容
- [ ] 第三方 OJ 远程评测与旧 Java 实际数据库自动迁移工具

## 参与贡献与许可

欢迎[报告问题](https://github.com/haoran37/HnieOJ-backend/issues/new/choose)、[参与开发](CONTRIBUTING.md)或[私密反馈安全问题](SECURITY.md)。

感谢[所有贡献者](https://github.com/haoran37/HnieOJ-backend/graphs/contributors)和参与测试的师生，感谢 [KHG420](https://github.com/KHG420) 提交的早期业务接入方案。OpenAI Codex 参与了代码实现、回归测试和文档整理。

[MIT License](LICENSE) · © 2026 HaoRan Lyu
