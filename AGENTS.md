# AGENTS.md

本文件是 Quicklaunch 的开发约定，人和编码 agent 都按它工作。规则与代码不一致时，以代码和测试为准，并在同一个 PR 里修正本文件。

## 项目概览

Quicklaunch 是一个 Listary 式的键盘启动器：全局热键唤出浮动面板，搜索应用、文件和文件夹，并对结果执行操作。

- 界面用 [MyGo](https://mygo.run/) 的原生 UI（package `ui`）编写，由 MyGo 在 GPU 上绘制，没有 HTML、JavaScript 和 webview。
- 正式支持 macOS 12+ 和 Windows 10/11，两个平台都要真机验证。Linux 只保证能编译、单元测试能通过。
- 应用常驻托盘，没有 Dock 图标和任务栏按钮，同一时间只运行一个实例。
- 应用名 `Quicklaunch`，slug `quicklaunch`，identifier `io.github.carloscage2026.quicklaunch`，Go 模块 `github.com/carloscage2026/quicklaunch`。identifier 和 slug 发布后不再修改：系统按它们保存授权、偏好和更新包。

## 先读这些

改代码之前，先读与改动相关的部分：

1. 本文件的「硬性规则」和「Go 代码规范」。
2. `.agents/skills/mygo-maintenance/SKILL.md`：MyGo 原生 UI 的视图、signal、线程和测试规则。
3. 锁定版本的 MyGo 源码和文档：`go list -m -f '{{.Dir}}' github.com/egoist/mygo` 给出目录，文档在其中的 `docs/`，API 用 `go doc github.com/egoist/mygo/ui` 查看。以锁定版本为准，不要凭网上的新版本文档写代码。
4. 改到的包的现有代码和测试。

## 硬性规则

- **不用 cgo。** 所有平台都要能在 `CGO_ENABLED=0` 下构建。原生能力只通过 MyGo 的 API、`golang.org/x/sys` 或 `syscall` 调用，禁止 `import "C"`。
- **只依赖 Go。** 不引入 Node、Bun、Rust 等运行时或构建依赖。新的 Go 依赖必须是纯 Go 实现、使用宽松的许可证（MIT、BSD、Apache-2.0），并在 PR 里说明为什么需要它。开发工具用 `go get -tool` 加进 `go.mod`，用 `go tool <名字>` 运行。
- **线程。** signal 只在主线程读写。磁盘读写、`mygo.Shell.InstalledApps` 这类耗时操作放在 goroutine 里，结果通过 `ui.NewAsync`、`c.Post` 或 `Window.Update` 回到主线程。任何时候都不能阻塞主线程。
- **视图。** 元素只在视图里创建（视图函数、`Children`、`Show`、`For`、`Dynamic`），不在事件处理函数、goroutine、`init` 或包级变量里创建。每个可交互的元素都要设置 `Label`，屏幕阅读器和测试都靠它找元素。
- **界面文字不硬编码。** 一律使用 `locales` 生成的函数；新增词条时英文和简体中文同时加。（国际化在搭好之前，临时文字只允许出现在占位视图里。）
- **外部命令不经过 shell。** 用 `exec.Command(程序, 参数...)` 执行，禁止拼接 shell 字符串；放进 URL 的用户输入必须用 `url.QueryEscape` 或 `url.PathEscape` 转义。
- **隐私。** 不收集遥测数据。日志里不记录用户的查询内容和搜索结果，只记录计数、耗时和错误。
- **密钥不进仓库。** `mygo-update.key`、证书和 p12/pfx 文件只保存在密码管理器和 GitHub secrets 里，`.gitignore` 已经挡住常见的文件名，不要绕过它。
- **测试结果不依赖真实时间。** 用注入的时钟，或推进 `ui.Tester` 的虚拟时钟（`tt.Advance`），不用 `time.Sleep`。会因为机器快慢而失败的测试，是需要修复的竞态，不是需要调大的超时。
- **不做未要求的事。** 不顺手重构、不加需求之外的功能；发现值得做的改进，写进 PR 描述或 issue。

## 目录结构

```
quicklaunch/
├── main.go             入口：单实例锁、激活策略，其余交给 internal/app
├── mygo.json           应用配置：名称、标识、版本、签名、更新、国际化
├── resources/          随应用打包的资源，icon.png 是应用图标
├── internal/
│   ├── app/            组装：生命周期、托盘、窗口、依赖注入、日志
│   └── views/          界面：panel（搜索面板）
└── .agents/skills/     MyGo 的 agent 技能，由 mygo init / install-skills 生成，不手改
```

平台相关的代码按文件名拆分：`_darwin.go`、`_windows.go`，再加一个 `_other.go`（`//go:build !darwin && !windows`），保证 Linux 能编译。

## 常用命令

```sh
go tool mygo dev                     # 开发版：构建、启动，代码变化时重建并重启
go tool mygo dev -lang zh-Hans       # 用简体中文运行开发版
go test ./...                        # 全部测试
go tool mygo vet .                   # go vet 加原生 UI 规则检查，覆盖整个模块
go tool staticcheck ./...            # 静态检查
go tool mygo build                   # 打包当前平台，输出到 build/<os>-<arch>/
go tool mygo build -platform darwin/arm64,windows/amd64   # 交叉打包
```

开发版的应用名是 `Quicklaunch Dev`，identifier 是 `io.github.carloscage2026.quicklaunch.dev`，数据和授权都和正式安装的应用分开。日志在 `PathLogs/quicklaunch.log`（macOS 是 `~/Library/Logs/Quicklaunch Dev/`），开发版同时输出到终端；`QUICKLAUNCH_LOG=debug` 打开调试日志。

## Go 代码规范

- **格式。** 提交前 `gofmt -l .` 必须没有输出。导入分三组，用空行隔开：标准库、第三方、本模块。
- **命名和注释。** 遵循 [Effective Go](https://go.dev/doc/effective_go) 和 [Go Code Review Comments](https://go.dev/wiki/CodeReviewComments)。每个包有包注释，每个导出的标识符有以其名字开头的文档注释。注释说明「为什么」和约束，不复述代码。
- **包的职责。** 业务逻辑写在不依赖 MyGo 的纯 Go 包里（匹配、索引、计算器、设置等），方便测试。系统调用（`mygo.Shell`、`GlobalShortcut`、`Updater` 等）放在接口后面，由 `internal/app` 注入真实实现，测试注入假实现。
- **错误。** 错误要么处理，要么返回，不能悄悄丢掉；确实要忽略时写注释说明原因。包装错误用 `fmt.Errorf("做什么: %w", err)`，判断用 `errors.Is` / `errors.As`。只有程序员错误（不可能发生的状态）才 `panic`。
- **日志。** 用 `log/slog`，消息用小写英文短语，附带键值对：`slog.Warn("index scan failed", "root", root, "err", err)`。不记录查询内容。
- **并发。** 共享状态要么只在主线程访问，要么用 mutex 或 `atomic` 保护，并在字段注释里写清楚。goroutine 必须有明确的退出方式（`context.Context` 或关闭的 channel）。涉及共享状态的包用 `go test -race` 验证。
- **文件写入。** 设置、历史等用户数据一律原子写入：写临时文件、fsync、rename。
- **依赖注入而不是全局变量。** 时钟、文件系统根目录、系统服务通过参数或结构体字段传入；包级变量只放常量性质的值（样式、默认配置）。
- **测试。** 纯逻辑用表驱动测试；构造文件用 `t.TempDir()`；视图用 `ui.NewTester`，并在测试末尾检查 `tt.Untracked()` 为空。
