<div align="center">

# HnieOJ Server

**用一个 Go 服务管理课程、比赛和评测队列，由独立沙箱执行提交代码**

<p>
  <a href="https://github.com/haoran37/HnieOJ-backend/actions/workflows/ci.yml"><img src="https://github.com/haoran37/HnieOJ-backend/actions/workflows/ci.yml/badge.svg?branch=master" alt="CI"></a>
  <img src="https://img.shields.io/badge/0.x-in_development-e5a12b" alt="0.x 开发中">
  <img src="https://img.shields.io/badge/Go-1.27-00add8" alt="Go 1.27">
  <img src="https://img.shields.io/badge/SQLite-3-346789" alt="SQLite 3">
  <img src="https://img.shields.io/badge/go--judge-sandbox-6256b8" alt="go-judge sandbox">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-3977c3" alt="MIT"></a>
</p>

[界面预览](#界面预览) · [快速开始](#快速开始) · [运维手册](docs/deployment.md) · [前端项目](https://github.com/haoran37/HnieOJ) · [参与贡献](CONTRIBUTING.md)

</div>

![运维仪表盘中的待评测队列、提交趋势和服务器资源](docs/images/dashboard.png)

HnieOJ 可以部署在一台 Linux 主机上。Go 服务同时托管网页和 API，SQLite 保存业务数据与待评测任务，题面图片和隐藏测试点存放在本地数据目录。无需单独部署 Redis、MySQL 或消息队列。

> **0.x 开发中，尚未正式发布。** 评分与贡献机制仍在设计。截图来自隔离演示环境，判题机离线时可以浏览与管理题库，提交需要等判题机恢复后才能完成评测。

## 从提交到出分

1. **接收提交**。服务检查题目可见性、课程或比赛资格，将提交写入持久队列。重启后可继续处理未完成的任务。
2. **隔离执行**。后端将编译与运行交给 [go-judge](https://github.com/criyle/go-judge)。支持普通评测、特殊判题和交互题，语言取决于服务器安装的工具链。
3. **查看结果**。学生可以查看提交记录，教师按班级导出成绩，管理员可以重判并核对结果变化。

## 界面预览

| 系统状态与存储空间 | 隐藏测试文件管理 |
| :---: | :---: |
| [![判题机、CPU、内存和磁盘](docs/images/status.png)](docs/images/status.png) | [![按文件管理输入与输出](docs/images/files.png)](docs/images/files.png) |

## 快速开始

以下命令用于本地试用。请安装 Go 1.27.5、Node.js 24 与 pnpm 10.28.2。若只开发 API，可以跳过前端构建。

```sh
git clone https://github.com/haoran37/HnieOJ-backend.git backend
git clone https://github.com/haoran37/HnieOJ.git frontend
cd frontend
pnpm install --frozen-lockfile
pnpm build
cd ../backend
go run .
```

打开 [本地站点](http://127.0.0.1:8080)。首次启动会初始化 SQLite、三道示例题和 `admin` 账号。从 `data/initial-password.txt` 读取初始密码，改密后删除该文件。可通过 [健康检查接口](http://127.0.0.1:8080/api/health) 确认服务已启动。

### 准备部署

- **运行判题机**需要支持沙箱隔离的 Linux 环境。按[部署与运维手册](docs/deployment.md)安装系统服务和语言工具链，再从后台的「判题机管理」启动判题机。不要将沙箱端口暴露到公网。
- **开放注册**前请先配置学院、年级和班级。支持直接注册、管理员审核和关闭注册。启用邮箱验证与找回密码需要配置 SMTP。
- **升级或迁移**前请停写并备份整个 `data/` 目录和配置。只备份 SQLite 会遗漏图片与测试文件。已有开发库由程序自动升级，详见[数据迁移说明](MIGRATION.md)。

## 贡献与许可

欢迎[报告问题](https://github.com/haoran37/HnieOJ-backend/issues/new/choose)、[参与开发](CONTRIBUTING.md)或[私密反馈安全问题](SECURITY.md)。

感谢[所有贡献者](https://github.com/haoran37/HnieOJ-backend/graphs/contributors)和参与测试的师生。感谢 [KHG420](https://github.com/KHG420) 提交的早期业务接入方案。OpenAI Codex 参与了代码实现、回归测试和文档整理。

[MIT License](LICENSE) · © 2026 HaoRan Lyu
