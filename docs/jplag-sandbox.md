# Ubuntu 24.04 站内查重部署与维护

当前支持 Ubuntu 24.04 amd64，使用 systemd、AppArmor 4、cgroup v2 与发行版 bubblewrap。每台主机授权一个后端服务。安装者使用具备 sudo 权限的普通账号，后端必须使用独立非 root 账号。仅在可信的发布目录执行脚本。升级前暂停查重，等当前组结束，备份后端程序、服务配置、完整 data 目录和站点配置。安装和回退会重启后端，安排维护窗口。

## 安装

按 [常规部署](deployment.md) 构建后端，连同本版本 deploy 目录一起上传。先确认本机安全设置。

```sh
sudo apt-get update
sudo apt-get install -y apparmor bubblewrap
systemctl is-active apparmor
cat /proc/sys/kernel/apparmor_restrict_unprivileged_userns
cat /sys/fs/cgroup/cgroup.controllers
```

预期 active、1，控制器包含 cpu、memory、pids。隔离网可从可信 Ubuntu 仓库准备本架构、同版本并已校验的软件包，依赖齐全后用 sudo dpkg -i 安装。缺少宿主能力时应联系平台，不调整宿主 sysctl 或公共 bwrap 的权限。

标准全新部署在项目指定的安装目录执行以下命令。

```sh
cd /opt/hnieoj
sudo sh deploy/install.sh --with-jplag
sudo bash deploy/jplag/setup.sh check
```

已有服务只安装沙箱，在可信后端发布目录运行以下命令。自定义部署替换 unit，脚本从 systemd 获取实际 User 和 ControlGroup，不依赖工作目录、UID 或实例名。已有同类 ExecStartPost 或 cgroup 委派规则时先备份并核对，避免两个脚本同时管理资源组。

```sh
unit=hnieoj.service
sudo bash deploy/jplag/setup.sh install "$unit"
sudo bash deploy/jplag/setup.sh check "$unit"
```

看到 JPlag sandbox OK 后，以站内超级管理员进入系统管理的 JPlag 页面，下载或上传目录中配套的 JAR 和完整 JDK。受限网络使用该页给出的文件和 SHA-256。选择版本，确认 Java、C、C++、Go、Python 3 探针均通过，再启用。启用时重新验证，首次运行可能需要数分钟。代理仅对对应管理路由设置足够的超时和上传容量，保留全局限制。程序安装不会改变学生 Java 环境。查重任务不自动判罚。

## 隔离边界与诊断

- root 管理 /usr/libexec/hnieoj/jplag/bwrap，权限 0750。程序来自 dpkg 校验通过的 /usr/bin/bwrap。专用组 hnieoj-jplag 不添加登录用户，服务通过 SupplementaryGroups 获得访问权。不要把专用文件放到后端可写目录。
- /etc/apparmor.d/hnieoj-jplag-bwrap 仅匹配上述绝对路径。按 [Ubuntu 24.04 用户命名空间说明](https://documentation.ubuntu.com/release-notes/24.04/) 使用带 userns 规则的 unconfined 兼容配置。它仅解决命名空间授权，文件系统与网络隔离由 Bubblewrap 执行。不要给公共 bwrap、Java 或整个后端添加该授权。
- systemd 的 50-hnieoj-jplag.conf 保留 NoNewPrivileges，后端和查重分别位于 backend、hnieoj-similarity 两个叶子。root 启动钩子在每次启动后设置 0.5 核、权重 10、768 MiB、禁用交换、64 个任务、禁止子组。初始化失败时后端仍能提供其他业务，检查失败必须停止查重。
- 每组直接进入独立 cgroup，检查限额和 kill 权限。程序核对系统副本、内核限制、沙箱内标签、零能力集、身份、回环接口、只读挂载及 128 MiB tmpfs，禁止创建嵌套用户命名空间。沙箱失败不会回退到宿主 Java。站内记录的已验证版本不能代替实时环境检查。
- check 应在空闲时执行。它检查系统包、活动策略、服务权限和实际资源组，并以服务身份运行无学生输入的命名空间探针。完整 JVM 和报告验证仍需站内自检。故障时先检查以下信息，关联同一时间窗口的进程与审计事件。

```sh
sudo journalctl -k -b | grep -E 'apparmor=.*(bwrap|userns|hnieoj-jplag)'
sudo journalctl -u "$unit" -b -n 60
sudo systemctl show "$unit" -p User -p ControlGroup -p Delegate -p NoNewPrivileges
sudo bash deploy/jplag/setup.sh check "$unit"
```

userns_create 后若出现 unprivileged_userns 拒绝 setpcap 或 net_admin，检查路径、策略是否加载以及服务实际组。cgroup 权限失败时核对 limits.sh、目录模式、控制器及服务是否有冲突的 drop-in。容器平台额外限制应由平台解决。不要开启特权容器或移除沙箱参数。

## 更新、重启与撤回

```sh
sudo bash deploy/jplag/setup.sh upgrade "$unit"
sudo bash deploy/jplag/setup.sh check "$unit"
# 回退上一次安装或更新
sudo bash deploy/jplag/setup.sh rollback "$unit"
# 或在站内暂停后撤销专用授权
sudo bash deploy/jplag/setup.sh uninstall "$unit"
```

- 重复 install 会按当前发行版刷新副本并重启服务。更新 bubblewrap 后副本不一致会拒绝查重，需执行 upgrade。内核、systemd、AppArmor 或后端升级后均重新 check 并执行站内五语言自检。重启后 systemd 重新创建资源组，AppArmor 从标准策略目录加载。用同一 check 命令核验。
- 安装保存最近一次配置到 root 专用 /var/lib/hnieoj-jplag，失败时尝试恢复。首次安装回退等同卸载。回退不降级系统包，旧副本与系统包不一致时继续拒绝执行。后端程序和数据按站点备份单独恢复。保留有历史报告引用的 JAR/JDK。
- uninstall 仅移除专用程序、策略、启动钩子和服务 drop-in，保留空组、备份、业务数据和历史报告。重复卸载安全。复装后先站内自检再启用。判题机控制服务不参与沙箱安装。
- 隔离验收可在空白虚拟机使用合成比赛，核验 100 份同题同语言代码有 4950 对分数、初始 50 对详情，按需生成下一对，分页检查、复核、暂停、重启后核对。仅在可销毁虚拟机做负向测试，逐项移除专用策略、模拟副本失配或修改专用 pids.max，确认 check 和站内探针均失败，再恢复。判题压力测试务必使用独立缓存、端口、资源组和合成任务。

## 开发者复验真实工具

在隔离的 amd64 测试机后端源码目录构建测试程序。设置 unit 为测试站服务名，version 为站内已完整安装的 Linux 组合标识，data 为其数据目录的绝对路径。测试程序只生成合成输入，固定校验测试 JAR，使用独立的临时 systemd 单元。不要在业务主机上同时跑验收和查重。

```sh
go test -c -o similarity.test ./internal/similarity
sudo install -o root -g root -m 0755 similarity.test /run/hnieoj-similarity.test
account=$(systemctl show -p User --value "$unit")
tools="$data/jplag/$version"
sudo systemd-run --unit=hjprobe --collect --pipe --wait \
  -p "User=$account" -p SupplementaryGroups=hnieoj-jplag -p NoNewPrivileges=yes \
  -p Delegate=cpu\ memory\ pids -p DelegateSubgroup=backend \
  -p 'ExecStartPost=+/usr/libexec/hnieoj/jplag/limits.sh hjprobe.service' \
  -E "HNIE_TEST_JPLAG_JAR=$tools/jar/tool.jar" -E "HNIE_TEST_JPLAG_JDK=$tools/jdk/home" \
  /bin/sh -ec 'sleep 2; exec /run/hnieoj-similarity.test -test.v -test.run "^TestLinuxSandbox"'
sudo rm -f /run/hnieoj-similarity.test
```

核对两个测试均为 PASS 并打印 pairs=4950、details=50、failed=0。SKIP 不计通过。超时清理后还需成功完成模板、短代码和五语言探针。未配置环境变量的常规 go test 不会执行这些真机测试。

## 首次验收记录

在签名和 SHA-256 校验过的 Ubuntu 24.04.5 官方云镜像中新建 KVM 虚拟机，2 vCPU、1800 MiB、禁外网，使用普通账号和 sudo。发行版 bubblewrap 0.9.0，JPlag 6.3.0。验证安装、重装、升级、手动回退、故障回退、两次卸载和复装。分别在暂停、卸载及重新启用后重启虚拟机。站内两次报告各有 4950 对，第一份经按需补算保留 51 对详情，第二份为 50 对。策略缺失、进程限额失配、专用副本过期、JDK 模块缺失均未通过探针。未调整全局用户命名空间开关。

临时测试主机使用独立 go-judge 实例，两个客户端线程以固定频率提交合成 Python 计算任务，每档每种条件各三轮，每轮 100 次。下表为各轮 p95 的中位数，等待从计划提交进入客户端队列算至发起请求，完成计至收到响应，均含客户端调度开销。并行组先启动站内查重再发送判题请求。1200 次结果均符合预期。

| 请求/秒 | 同时查重 | 等待 p95 毫秒 | 完成 p95 毫秒 | 实际吞吐/秒 |
| --- | --- | ---: | ---: | ---: |
| 20 | 否 | 0.4 | 90.6 | 19.90 |
| 20 | 是 | 0.2 | 88.4 | 19.90 |
| 25 | 否 | 26.1 | 107.0 | 24.77 |
| 25 | 是 | 70.4 | 151.4 | 24.73 |

另对同一组两份合成 C++ 样本单独采样，空闲和并行 20 请求/秒时，查重子进程分别运行 19.26 和 19.04 秒，资源组内存采样峰值约 93.4 和 93.9 MiB，临时盘观测峰值均为 20 KiB。该数据仅反映小组样本。25 请求/秒的并行组最慢一轮完成 p95 达 252.6 毫秒。现有调度会在有待判、编译或运行中的提交时延后启动，已经启动的组仍可能与后到提交重叠。高峰期建议预先暂停调度，在目标硬件上按实际负载复测。
