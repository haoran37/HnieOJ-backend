# HnieOJ 部署与运维

[返回项目首页](../README.md)

## 登录与缓存

在后台系统配置中调整空闲退出开关、各角色空闲分钟数和最长登录小时数。学生默认 60 分钟 / 168 小时，助教与教师 60 分钟 / 72 小时，管理员和超级管理员 30 分钟 / 24 小时。比赛专用账号免空闲退出，有明确结束时间的比赛按结束时间限制登录。缩短时限对已有会话生效，延长时限不会推迟已签发 Cookie 的到期时间。

浏览器仅在用户操作时上报活跃状态，常规上报间隔至少 10 秒。服务端按 SQLite 会话记录校验，配置轮询与通知不会续期。默认提前 5 分钟提醒，空闲时限不足 10 分钟时提前一半时间提醒。代码草稿按用户、题目、语言和活动保留在当前标签页，关闭标签页可能丢失。

单进程缓存站点配置 5 秒，后台保存后立即失效。带版本哈希的构建资源可缓存一年，页面入口和公开头像、公开题面图片重新验证后复用。受限图片和业务 JSON 禁止缓存。部署时请同时替换前端和后端。

## 一键部署（发布 GitHub Release 后）

在前后端仓库推送相同版本标签（例如 `v0.1.0`）并由 CI 生成 Release 资产后，可在目标 **Ubuntu 24.04 x86-64** 主机上使用 `deploy/quick-install.sh` 一键下载、校验 SHA-256 并完成安装或升级（保留已有 `data/` 与 `site.env`）：

```sh
# 在线安装指定版本（含语言工具链）
sudo bash deploy/quick-install.sh --version v0.1.0

# 同时初始化站内 JPlag 查重沙箱
sudo bash deploy/quick-install.sh --version v0.1.0 --with-jplag

# 离线/压测目录预演（不访问外网，需含 hnieoj-linux-amd64.tar.gz、hnieoj-web.tar.gz 与校验文件）
sudo bash deploy/quick-install.sh --offline-dir /path/to/release-artifacts --skip-toolchain
```

可选参数包括 `--addr <host:port>`（写入 `site.env` 的 `OJ_ADDR`）、`--mirror <url-prefix>`（GitHub 下载加速前缀）与 `--help`。脚本默认安装至 `/opt/hnieoj`，并在升级前将旧程序与旧 `web/` 备份至 `/opt/hnieoj/.backup-<时间戳>/`。

## Linux 手动部署

在 Ubuntu 24.04 x86-64、systemd 和 cgroup v2 环境做过联调。目标机器需能启动 go-judge 沙箱并安装对应语言工具链。在构建机的后端目录生成 Linux 可执行文件。

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o hnieoj .
```

将 `hnieoj` 和 `deploy/` 复制到服务器 `/opt/hnieoj/`，前端 `dist/` 的内容复制到 `/opt/hnieoj/web/`。安装目录、可执行文件和部署文件由 root 持有。以下操作在服务器执行。

```sh
cd /opt/hnieoj
apt-get install -y gcc g++ python3 golang-go openjdk-17-jdk-headless
sh deploy/install.sh
systemctl status hnieoj hnieoj-control.path
curl -fsS http://127.0.0.1:8800/api/stats
```

安装脚本建立专用系统账号，启动 HTTP 服务与判题机控制单元。后端默认仅监听本机 8800，关闭注册。第一次从 SSH 隧道或 HTTPS 访问，在个人设置中修改密码。进入后台的系统管理、判题机管理，先下载判题机，再启动。需能访问 GitHub Releases。下载失败时也可以把对应上游 release 文件复制到 `data/go-judge_1.14.2_linux_amd64`，确保 hnieoj 账号能读取。启动前会校验 SHA-256。

判题机只监听 `127.0.0.1:5050`。systemd 监听受限控制目录，仅处理启动、重启和停止。HTTP 进程以普通用户运行。控制脚本只安装预设版本，通过独立摘要校验后替换 root 持有的程序。升级时须同步部署后端与 `deploy/judge-control.sh`。控制脚本在 systemctl 成功后将请求重命名为同名 .ok 文件，后端还会核验实际运行版本。上游更新时同步调整 `internal/judge/versions.go` 和 `deploy/judge-control.sh` 的版本与摘要，再在测试机验证。`deploy/mount.yaml` 源自上游 Linux 挂载配置，补充 Java 17 所需的只读目录。

站内赛后查重按[单独的沙箱部署说明](jplag-sandbox.md)配置，保留公共 Bubblewrap 和全局用户命名空间限制。

在容器中，下载校验通过只代表判题机程序可用。若启动提示 cgroup 文件系统只读，需由平台提供可委派的资源组。如果创建沙箱时报 `operation not permitted`，还需平台支持创建隔离命名空间。应用内更换版本无法补齐这些权限。可将 go-judge 部署在支持隔离的独立 Linux 主机，通过受保护的内网或隧道接入，在后端配置 `OJ_JUDGE_ADDR` 和对应的 `OJ_JUDGE_TOKEN` 后重启服务。不要关闭隔离或直接在应用进程中运行提交代码。

如需调整地址，在 `/opt/hnieoj/site.env` 写入相应环境变量后执行 `systemctl restart hnieoj`。面向实际用户时，在本机前置 HTTPS 反向代理，仅将 HTTP 站点转发给代理，启用 `OJ_HTTPS=1`，不要公开 5050。可用 `journalctl -u hnieoj -u hnieoj-judge -u hnieoj-control` 排查服务问题。

| 变量 | 直接运行的默认值 | 用途 |
| --- | --- | --- |
| `OJ_ADDR` | `127.0.0.1:8080` | HTTP 监听地址 |
| `OJ_WEB` | `../frontend/dist` | 已构建的前端目录 |
| `OJ_DATA` | `data` | SQLite 数据、首次密码、判题机文件、images 图片和 testdata 测试点 |
| `OJ_REGISTRATION` | `open` | 注册策略，可填 `closed`、`review`、`open`。后台保存过的设置优先 |
| `OJ_HTTPS` | 未设置 | 为 HTTPS 代理后的会话 Cookie 加 Secure |
| `OJ_JUDGE_ADDR` | 未设置 | 设置为已有 go-judge 的 `主机:端口` 后关闭本机安装和启停操作 |
| `OJ_JUDGE_TOKEN` | 未设置 | 对接已配置鉴权的外部 go-judge |
| `OJ_JUDGE_AUTOSTART` | 开启 | 设为 `0` 时后端启动时不自动重启已安装的判题机 |

## 数据库

后端只使用一份规整后的建库脚本 `schema.sql`。新实例启动时直接建立完整的 SQLite 结构，数据库版本为 25（包含统一评分、社区贡献与赛后查重表结构、视图、索引、幂等初始化与触发器）。已有开发库请先备份，再由程序启动时自动识别和升级。不要对旧库手动执行建库脚本，以免跳过数据转换。详见 [迁移说明](../MIGRATION.md)。

## 验证与维护

- 在全新的测试实例目录执行 `python3 deploy/smoke.py`。它会读取初始密码，在 8800 端口创建真实提交，检查五种语言的通过、错误答案、编译错误和重判。不要在正式数据上运行。同机启动另一套 go-judge 时必须单独设置 `-dir` 缓存目录、`-cgroup-prefix` 和监听端口，避免退出清理默认缓存时影响现有进程。
- 单题和批量导出均使用 ZIP，包含题面、图片和隐藏测试文件。仍可导入历史 JSON。前台只返回题面和样例。隐藏数据支持同名 `.in`、`.out` 文件，每题 1 至 200 组，单文件最多 16 MiB，每题合计最多 128 MiB，批量题包测试数据最多 256 MiB。时间单位为 ms，内存为 MiB。
- 特殊判题的校验器接收输入、标准答案、选手输出、结果文件四个路径参数。交互器接收输入、标准答案、结果文件三个路径参数，标准流与选手程序对接。可写入 `{"status":"accepted","score":100}` 或 `{"status":"wrong_answer","score":0}` 等 JSON。校验器或交互器正常退出才采信结果文件，未写结果时按通过处理。非零退出码 1 或 2 表示错误答案，其他非零退出、超时、超内存等异常按判题失败处理。选手进程异常时该测试点不得分。耗时和内存统计只取选手进程。
- 备份前停止 `hnieoj`，保留整个 `data` 目录及 `site.env`，备份文件按私密数据保护。升级前同时保留上一版可执行文件及静态资源。当前建表针对首版新库，未实现旧 Java 数据的自动迁移。
- Windows 调试按本机已安装的 C、C++、Python 工具链显示语言。学校正式部署前应在目标 Linux 环境复核资源隔离、并发负载、备份恢复与 HTTPS。


## 比赛模式和内网访问

在系统配置中选定一场已公开且尚未结束的站内比赛，可启用比赛模式。参与者只可访问指定比赛的报名、题目、提交和榜单。管理员可继续使用后台。比赛结束后，站点自动解除限制。

仅内网访问需要在服务端配置 OJ_INTRANET_CIDRS，值是逗号分隔的可访问网段。超级管理员须从允许的网络启用开关。在反向代理后部署时，将实际代理地址配置在 OJ_TRUSTED_PROXY_CIDRS，并让代理传递客户端地址。未列入信任范围的对端按连接地址识别。启用前应从一台允许接入的机器确认访问路径。公开预览默认关闭此项。


## 账号邮箱验证和密码找回

超级管理员先保存 SMTP 配置并发送测试邮件。网站设置中分别开关个人邮箱验证与忘记密码。公开注册时邮箱可选，限制后缀时强制验证码注册。注册审核与邮箱验证独立，所有自助注册都需要选择已配置的学院、年级和班级。账号可在个人设置验证当前邮箱。变更邮箱由原有资料审核处理，获批后需重新验证。密码找回只向当前已验证的邮箱投递验证码。成功改密会退出原有会话。
