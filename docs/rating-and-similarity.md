# 比赛计分、赛后查重与 JPlag 管理接口

[返回部署手册](deployment.md) · [JPlag 沙箱运维](jplag-sandbox.md) · [返回项目首页](../README.md)

本文合并原根目录的 `contest_rating_api.md`、`similarity_api.md` 与 `jplag_manager_api.md`，作为 v25 评分、查重与 JPlag 管理的统一接口速查。所有写请求均需携带 `X-OJ-Request: 1`，时间戳统一为 Unix 秒，字段采用小驼峰命名。

---

## 1. 比赛计分接口

创建、编辑、列表和详情沿用 `activities` 接口，新增字段：

- `autoSimilarityCheck`（布尔）：赛后自动查重（创建和复制默认关闭，编辑省略时保留）。
- `ratingEnabled`（布尔）：个人比赛计分声明（仅赛前新建且至少包含两个独立题族的站内个人赛支持声明）。
- `ratingLocked`（布尔，只读）：旧赛或已开赛为 `true`。锁定后不能修改声明、资料范围、计分规则、开赛时间、个人组与计分题目。
- `ratingMaterials`（字符串）：允许资料范围，启用计分时必填，最多 500 字。

仅具备比赛管理权限的教师及管理员可调用以下接口：

- `GET /api/admin/activities/{id}/rating-preview`
  返回 `{status, message, token, revision, participants, families, acCount, rated, canConfirm, rows:[{uid, score, penalty}]}`。
  - `status`：`legacy`（旧赛）、`pending`（未结束或判题中）、`unrated`（仅判断练习）、`no_evidence`（区分不足）、`rated`（可计分）、`confirmed`（已确认）、`changed`（赛果变化待修订）。
  - `revision`：已确认版本号，`0` 表示未确认。接口不返回内部预测分。
- `POST /api/admin/activities/{id}/rating-confirm`
  传入 `{"token":"预览返回值","revision":0,"reason":"说明"}`。修订时必须填写 `reason`，确认后进入统一发布队列，未确认的已声明比赛不发布。
- `PUT /api/admin/activities/{id}/rating-binding`
  管理员传入 `{account, person, reason}`（账号 UID 与个人 UID，`person: 0` 解除绑定）。修订后需重新核实并确认计分赛果。

### 发布与回退说明

- 新库直接建立 SQLite v25 结构。旧库（v24 及更早）启动升级后默认保留旧榜展示，管理员在「系统管理 → 评分与贡献」核对期初记录、排除数量、任务错误与水位，确认待处理为零后再切换至新榜。
- 「回退到旧榜」仅恢复旧统计口径并保留新流水与版本快照。不要手动降低 `user_version` 或使用旧版二进制直接打开 v25 数据库。
- 期初排除数按 AC 记录统计，不是独立题族数。题难校准以北京时间 1–6 月、7–12 月划分学期周期，单学期单题族最多调整 ±30 分；已用于计分声明的题族禁止合并。

---

## 2. 赛后查重接口

基础路径：`/api/admin/contests/{id}/similarity/runs`（比赛负责人或管理员访问，沿用本站响应包装）。

- `GET /`：返回 `Run[]`，最新在前。
- `POST /`：传入 `{requestId:string, problem?:string, force?:boolean}`，返回 `{id:number, merged:boolean}`。`requestId` 必填，重试复用。
  - `Run`：`{id, problem, version, state, reason, created, updated, stale:boolean, total, done, selected, parsed, omitted, pairs, details, pending}`。
  - `problem` 空串表示全场；`state` 为 `waiting / queued / running / completed / partial / uncovered / failed / cancelled`；`reason` 为中文说明。
- `GET /{run}`：返回 `{run:Run, groups:[{id, problem, language, state, reason, selected, parsed, pairs, details}], omissions:[{problem, name, reason}]}`。
- `POST /{run}/retry` 或 `/{run}/cancel`：传入空对象 `{}`。
- `GET /{run}/pairs?page=1&size=20&problem=&language=&keyword=&status=`：返回 `{total, items:Pair[]}`，支持中文名、账号和队名搜索。
  - `Pair`：`{id, problem, language, a, b, avg, max, detail, detailState, status, note, reviewer, reviewed}`。相似度及覆盖率范围均为 `0~1`。
  - `detailState` 为 `none / queued / running / ready / failed / mismatch`。
- `GET /{run}/pairs/{pair}`：返回 `{pair:Pair, codeA, codeB, first, second, matches:[{startA, endA, startB, endB}]}`（行号从 1 起）。
- `POST /{run}/pairs/{pair}/generate`：传入空对象 `{}`，按需生成代码对照详情。
- `POST /{run}/pairs/{pair}/review`：传入 `{status:"pending"|"excluded"|"investigate", note:string}`，非待复核状态须填写备注（最多 4000 字节）。
- `POST /api/admin/contests/{id}/similarity/template`：传入 `{problem, language, template}`。仅接受本场题号和支持语言，空字符串移除模板。仅填写公开分发的起始代码，禁止提交标准答案；审计仅记录模板摘要。

分组限额：每组最多 100 份代码、4950 对分数，单份 ≤ 256 KiB，整组含模板 ≤ 8 MiB。

---

## 3. 站内 JPlag 管理 API

> `main.go` 仅对 `POST /api/admin/jplag/upload` 豁免全局请求体大小限制，仍走完整鉴权与限流链路。所有成功响应返回最新状态对象，错误沿用 `{error:string}`。

- `GET /api/admin/jplag`
  - 教师及以上返回：`{state:"uninstalled"|"error"|"paused"|"ready"|"running", ready:boolean, enabled:boolean, version:string, message:string}`。
  - `ROOT` 额外返回：`{platform, freeBytes, queue, currentTask, lastFailure, busy, versions:Version[]}`（`freeBytes=-1` 表示未知，`currentTask=0` 表示无任务）。
  - `Version`：`{version, jar:Package, jdk:Package, verified, languages:Record<string,boolean>, referenced, installed, problem}`。
  - `Package`：`{name, url, sha256, license, maxBytes, installed, source}`。
- `POST /api/admin/jplag/download`：`{version, kind:"jar"|"jdk"}`（仅 `ROOT`）。
- `POST /api/admin/jplag/upload?version=...&kind=jar|jdk`：`multipart/form-data` 单文件字段 `file`（仅 `ROOT`）。
- `POST /api/admin/jplag/probe` 或 `/api/admin/jplag/use`：`{version}`（仅 `ROOT`）。
- `POST /api/admin/jplag/enable` 或 `/api/admin/jplag/pause`：`{}`（仅 `ROOT`）。
- `DELETE /api/admin/jplag/versions/{version}`：删除非当前且无历史引用的版本（仅 `ROOT`，允许清理部分安装）。

### 运行条件与安全约束

- 程序、下载临时文件和配置位于数据目录私有子目录 `jplag/`，**严禁**映射为静态资源目录。仅接受清单内的官方包并强制校验大小与 SHA-256，不允许覆盖已安装程序包。
- 反向代理仅需为 `POST /api/admin/jplag/upload` 放宽请求体与超时限制（JAR 上限 128 MiB，JDK 按清单大小另留 1 MiB multipart 开销）。
- 实际执行要求 Ubuntu 24.04 amd64、systemd、AppArmor 4、可委派 cgroup v2 与 bubblewrap。具体安装、核验与回退步骤见 [JPlag 沙箱部署与维护](jplag-sandbox.md)。
- 判题队列忙、可用内存低于 1 GiB 或可用磁盘低于 512 MiB 时自动延后调度。每组限时 2 分钟、临时盘 128 MiB，并限制在独立空叶子组 `hnieoj-similarity` 内。
- 暂停调度后保留已有任务和引用版本，切换版本前自动重新自检。正式使用前请按学校申诉期限确认历史报告保留政策。
