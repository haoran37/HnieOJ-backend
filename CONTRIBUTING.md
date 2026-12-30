# 参与 HnieOJ 开发

欢迎提交可复现的问题、用例、界面与文档改进。新功能先在 [Issues](https://github.com/haoran37/HnieOJ-backend/issues) 说明谁会使用、当前如何操作以及希望改善什么。安全问题请走[私密反馈](SECURITY.md)。

## 从本地开始

从 `master` 新建主题分支。按 [README](README.md) 启动开发环境，用独立数据目录和虚构账号验证。每个 PR 聚焦一项变更，跨仓库变更请相互链接并说明部署顺序。

```sh
go mod verify
go vet ./...
go test -count=1 -timeout 15m ./...
```

提交前对改动的 Go 文件运行 `gofmt`。业务权限变更请覆盖允许和拒绝路径。修改 SQLite 结构时同步维护新库建表、旧库升级和数据保留用例。真实判题测试需要独立 Linux 沙箱和专用工作目录，详见[运维手册](docs/deployment.md)。

## 旧版业务参考

早期 Java 服务的比赛报名、作业归属与成绩统计讨论见 [#10](https://github.com/haoran37/HnieOJ-backend/pull/10)。当前系统采用 Go 与 SQLite（v25），迁移时请以[业务核对表](MIGRATION.md)、[评分与查重接口速查](docs/rating-and-similarity.md)和现行测试为准。

## 提交与版本

在 PR 中写明用户可见变化、测试结果和未覆盖的边界。提交请勿包含构建产物、数据库、凭据或真实用户数据。提交贡献即同意按本仓库 MIT 许可证提供相应代码。

普通分支推送和 PR 不会发布。只有维护者明确决定发版并推送 `vX.Y.Z` 标签后，CI 才会将已验证的压缩包、SHA-256 清单和自动生成的说明上传至 GitHub Release。`vX.Y.Z-rc.1` 等预览标签生成预发布版本。前后端分别构建，发布时应使用同一版本号。
