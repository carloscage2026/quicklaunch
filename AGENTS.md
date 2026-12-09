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
- **界面文字不硬编码。** 一律使用 `locales` 生成的函数；新增词条时英文和简体中文同时加。
- **外部命令不经过 shell。** 用 `exec.Command(程序, 参数...)` 执行，禁止拼接 shell 字符串；放进 URL 的用户输入必须用 `url.QueryEscape` 或 `url.PathEscape` 转义。
- **隐私。** 不收集遥测数据。日志里不记录用户的查询内容和搜索结果，只记录计数、耗时和错误。
- **密钥不进仓库。** `mygo-update.key`、证书和 p12/pfx 文件只保存在密码管理器和 GitHub secrets 里，`.gitignore` 已经挡住常见的文件名，不要绕过它。
- **测试结果不依赖真实时间。** 用注入的时钟，或推进 `ui.Tester` 的虚拟时钟（`tt.Advance`），不用 `time.Sleep`。会因为机器快慢而失败的测试，是需要修复的竞态，不是需要调大的超时。
- **不做未要求的事。** 不顺手重构、不加需求之外的功能；发现值得做的改进，写进 PR 描述或 issue。

## 目录结构

```
quicklaunch/
├── main.go             入口：先识别 `--ntfs-helper`（提权代理，不建窗口），再是单实例锁、激活策略，其余交给 internal/app
├── e2e.go              带 e2e 构建标签时引入 automation 插件，供冒烟测试和 agent 驱动界面
├── mygo.json           应用配置：名称、标识、版本、签名、更新、国际化
├── resources/          随应用打包的资源，icon.png 是应用图标
├── locales/            界面词条：en.json（源语言）、zh-Hans.json，以及生成的 catalog_gen.go
├── internal/
│   ├── app/            组装：生命周期、托盘、窗口、依赖注入、日志
│   ├── actions/        对结果的操作：打开、显示、复制、终端、废纸篓
│   ├── calc/           计算器：表达式的解析和求值、结果的格式化，以及排在最前面的 Provider
│   ├── commands/       关键字命令：网页搜索、打开文件夹或文件、运行程序；校验和参数替换，不执行
│   ├── fsutil/         原子写文件：临时文件、fsync、rename
│   ├── history/        使用记录：按周减半的使用频率、收藏、最近使用（history.json）
│   ├── hotkey/         全局热键：默认值、回退、更换、录制时暂停
│   ├── index/          文件索引：根目录、排除规则、扫描、紧凑存储、并行搜索、快照、监听与增量刷新；NTFS 根用 MFT 建库（ntfs.go），用 USN Journal 增量跟随（tail.go、overlay.go），再压缩并回基础 segment（compact.go）
│   ├── match/          匹配引擎：规范化、命中等级、拼音（全拼和首字母）、命中位置
│   ├── ntfs/           Windows 上读 NTFS 卷：USN 记录的解析、Source 和 Provider 接口、直连读取、提权代理（管道协议、服务端、客户端）；子包 ntfstest 是内存里的假卷
│   ├── permissions/    macOS 授权：完全磁盘访问的检查和引导、受保护的文件夹
│   ├── search/         结果类型、合并排序；子包 apps（已安装应用）、files（文件索引）、keywords（关键字和兜底的网页搜索）
│   ├── settings/       设置：settings.json 的读写、版本迁移、损坏时备份
│   ├── system/         系统调用的接口 Shell、真实实现 Desktop 和测试用的 Fake，以及文件监听
│   ├── update/         更新通道：beta 开关告诉 updater 插件是否接收 prerelease；Updater 接口和测试用的 Fake
│   └── views/          界面：panel（搜索面板）、prefs（设置窗口和首次启动的欢迎窗口）、icons（图标缓存）、theme（共享样式）
├── tools/              开发工具：commitlint（提交信息校验）、release（发版）、ntfsprobe（Windows 上只读地探测 NTFS 控制码，不输出文件名），共享代码在 tools/internal
├── scripts/            脚本：e2e-smoke.sh（端到端冒烟测试）、macos-selfsigned-cert.sh（生成 macOS 签名证书）
├── docs/               文档：signing.md（签名、更新密钥和 CI 的 secrets）、ntfs.md（NTFS 快速索引的设计、权限模型、排错和 Windows 真机验证清单）
├── CHANGELOG.md        更新日志，由 tools/release 写入，更新窗口显示其中对应版本的段落
├── .githooks/          git 钩子：commit-msg 调用 commitlint
├── .github/            工作流（ci.yml 检查每次推送和 PR，release.yml 构建和发布）和 PR 模板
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
go tool actionlint                   # 检查 .github/workflows 下的工作流
scripts/e2e-smoke.sh                 # macOS 上端到端地走一遍主要流程，截图存到 build/e2e/
go tool mygo build                   # 打包当前平台，输出到 build/<os>-<arch>/；macOS 13 上加 -skip-dmg（它的 ditto 没有 --noclone）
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

## 原生 UI 规范

界面全部用 MyGo 的原生 UI 编写。完整规则见 `.agents/skills/mygo-maintenance/SKILL.md`，这里列出本项目最常用到的部分。

- **视图只运行一次。** 视图函数在窗口创建时运行一次，元素一直存在到窗口关闭。会变化的内容交给绑定：给属性传 signal、memo 或函数（`ui.Text(func() string {...})`、`s.Dynamic(...)`），结构变化用 `ui.Show`、`ui.For`、`ui.Dynamic`。在视图体里直接 `Get()` 一个 signal 只读一次、不会更新，`go tool mygo vet .` 会报出来。
- **状态放在 signal 里。** 可比较的值用 `ui.NewSignal`，切片和结构体用 `ui.NewSignalFunc(v, equal)` 并且每次 `Set` 一个新副本，不原地修改。跨组件共享的状态放在模型结构体（如 `panel.Panel`）的字段里，由 `New` 创建。
- **耗时工作在 goroutine 里。** 搜索用 `ui.NewAsync`：键变化时它会取消旧请求，新结果到达前保留旧结果。视图外的 goroutine 用 `Window.Update` 回到主线程改 signal；视图内取 `c := ui.Current()` 后用 `c.Post`。
- **长列表用 `ui.List`。** 它只创建可见的行。行的 key 用结果的稳定 ID（`search.Result.ID`），不要用下标。
- **样式。** 共享的样式放在 `internal/views/theme`，颜色只用 `s.Palette` 里的主题色，它们跟随系统的浅色/深色外观。尺寸单位是 DIP。
- **快捷键。** 窗口内的快捷键用 `ui.Shortcut`；应用自己的组合键用 `theme.Primary`（macOS 是 Command，其他平台是 Control）。全局热键只通过 `internal/hotkey` 注册。
- **可访问性和测试。** 可交互的元素都设 `Label`（按钮的文字本身就是 Label），列表设 `RowLabel`。测试通过 Label 找元素：`tt.Click("Search")`。
- **面板窗口。** 面板创建一次、隐藏而不关闭（`OnClose` 里 `PreventDefault`），失去焦点时隐藏；退出时允许关闭，否则会取消退出。

## 国际化

- 词条在 `locales/`：`en.json` 是源语言，包含所有词条和给译者的说明（`@key` 的 `description`）；`zh-Hans.json` 是简体中文翻译。格式是 ARB，消息用 ICU MessageFormat（`{count, plural, one {# file} other {# files}}`）。
- `go tool mygo generate .`（`mygo dev` 和 `mygo build` 也会运行）根据词条生成 `locales/catalog_gen.go`，每个词条一个带类型的函数，如 `locales.PanelHintToggle(keys)`。生成的文件要提交，CI 用 `go tool mygo i18n check -generated .` 检查它是否最新。
- 词条的 key 用小驼峰，按界面位置加前缀，如 `panel…`、`tray…`、`kind…`、`settings…`，相关词条排在一起。
- 视图里把词条函数本身交给属性（`.Placeholder(locales.PanelPlaceholder)`），或在绑定里调用，切换语言时界面会原地更新。不要在视图体里把词条和其他文字拼接后再显示。
- 测试默认使用英文；需要检查中文时调用 `tt.SetLocale("zh-Hans")`。用 `go tool mygo dev -lang zh-Hans` 以中文运行开发版，`-lang en-XA` 用伪语言检查文字是否被截断。
- 应用名 `Quicklaunch` 不翻译。

## 测试规范

- **纯逻辑**（match、calc、index、search、history、settings、commands、tools）写表驱动测试。目录树用 `t.TempDir()` 构造，时间用注入的时钟。golden 文件放在 `testdata/`，用 `go test ./<包> -update` 重写，看过差异再提交。
- **系统调用**放在接口后面，测试换成假实现：`system.Fake`（Shell）、`update.Fake`（Updater），视图包里有假的热键和历史。不要在单元测试里调用真实的 `mygo.Shell`、全局热键或 updater 插件。
- **NTFS**：所有读卷的逻辑跑在 `ntfs.Device` 后面，测试用 `ntfstest.Volume`，它在内存里维护 MFT 记录（含会复用的序列号）和 USN Journal，并按字节回答四个控制码，解析器和分页、取消、错误映射都被测到。`ntfstest.Clock` 是测试推进的时钟，`Config.Clock` 把它交给索引；用 `Clock.BlockUntil` 等索引设好计时器再 `Advance`，不用 `time.Sleep`。索引的 NTFS 测试都拿「新建一份列表」当对照：增量更新后的索引必须和对同一个卷重新列出的结果逐条相同。只有 `*_windows.go` 里的系统调用不在这些测试里；它们的集成测试（`volume_windows_test.go`）在进程没有管理员权限时跳过。
- **视图**用 `ui.NewTester`，像用户一样操作：按 Label 点击（`tt.Click("Get Started")`）、输入、按键，用 `tt.Advance` 推进虚拟时钟，异步结果用 channel 控制何时返回。每个视图测试的末尾检查 `tt.Untracked()` 为空。
- **竞态**：涉及共享状态的包用 `go test -race` 跑，至少 `./internal/index/... ./internal/match/... ./internal/search/... ./internal/ntfs/...`。
- **基准测试**（`BenchmarkSearch1M`、`BenchmarkScan`、`BenchmarkGrade`，以及 NTFS 的 `BenchmarkBuildMFT1M`、`BenchmarkApply1K`、`BenchmarkSearch1MWithOverlay`、`BenchmarkCompact1M`）用 `go test ./internal/index ./internal/match -run '^$' -bench .` 运行，只记录结果，不作为通过条件。目标是：从按下热键到面板出现小于 50 ms；索引有 100 万条时单次搜索的 p95 小于 30 ms、常驻内存小于 150 MB；从 MFT 记录建库在 5 秒 CPU 内、压缩一次在 500 ms 内。
- **端到端**：`scripts/e2e-smoke.sh` 在 macOS 上构建带 `e2e` 标签的应用和 `mygo-automation`，用一个临时的主目录启动应用（不碰用户自己的数据和文件），依次走过首次启动的欢迎窗口、按名字和拼音首字母搜文件、计算器和设置窗口，把截图存到 `build/e2e/`。改了界面的 agent 跑完它，再看截图确认布局和文字。它不在 CI 里运行。
- **手动驱动界面**时同样隔离数据：

  ```sh
  go build -tags e2e -o /tmp/ql . && go build -o /tmp/mygo-automation github.com/egoist/mygo/plugins/automation/cmd/mygo-automation
  HOME="$(mktemp -d)" MYGO_LOCALE=en MYGO_AUTOMATION=/tmp/ql.sock /tmp/ql &
  /tmp/mygo-automation open --socket /tmp/ql.sock && /tmp/mygo-automation snapshot -i
  ```

  `mygo-automation skills` 有完整的命令说明：`press`、`fill`、`key`、`wait --text`、`screenshot`。用完结束应用的进程。
- Windows 上的行为只能在真机上验证，没验证的在 PR 里写明。

## 提交规范

提交信息用英文，格式是 [Conventional Commits](https://www.conventionalcommits.org/zh-hans/v1.0.0/)：

```
<type>(<scope>)!: <subject>

<body：说明为什么要改，而不是改了什么>

BREAKING CHANGE: <破坏了什么，用户要怎么做>
```

- **首行** 不超过 72 个字符。`(<scope>)` 可以省略；`!` 只用于破坏性变更。冒号后面恰好一个空格。
- **subject** 用英文祈使句（`add`，不是 `added` 或 `adds`），首字母小写，结尾不加句号。首行不能有中文、日文或韩文字符。
- **body** 可选，和首行之间空一行，每行不超过 100 个字符（含 URL 的行除外）。正文用英文，可以引用非英文的原文（如文件名）。
- **破坏性变更** 在冒号前加 `!`，或者加脚注 `BREAKING CHANGE: <说明>`（大写，写在行首）。
- **禁止** 在提交信息的任何位置写 `[skip ci]`、`[ci skip]`、`[no ci]`、`[skip actions]`、`skip-checks: true` 等，引号里也不行：它们会让 GitHub 跳过工作流。
- `fixup!`、`squash!`、`amend!` 只在本地使用，合并前用 `git rebase -i --autosquash` 压掉，CI 会拒绝它们。git 自己生成的合并提交（`Merge branch ...`）和回滚提交（`Revert "..."`）可以保留原样。

示例：

```
feat(search): add pinyin initials matching
fix(index): skip junctions on Windows
perf(match): avoid allocating in the ranking loop
build(deps): bump mygo to v1.0.0-beta.8
docs: describe the release flow
```

### type

只有 `feat`、`fix`、`perf` 和破坏性变更会写进 CHANGELOG 和更新说明。

| type | 用途 |
|---|---|
| `feat` | 用户能感知的新功能 |
| `fix` | 修复缺陷 |
| `perf` | 性能改进，行为不变 |
| `refactor` | 重构，行为不变 |
| `docs` | 只改文档 |
| `test` | 只改测试 |
| `build` | 构建、依赖、打包配置（`go.mod`、`mygo.json`） |
| `ci` | GitHub Actions 工作流 |
| `chore` | 其他杂项，包括发布提交 `chore(release): v<版本>` |
| `revert` | 回滚之前的提交 |
| `style` | 只改格式，不影响代码含义 |

### scope

scope 可以省略。只能使用下表中的值；新增 scope 时同时改这张表和 `tools/internal/conventional` 里的列表，`TestScopesDocumented` 会检查两者一致。

| scope | 范围 |
|---|---|
| `panel` | 搜索面板的界面和交互 |
| `search` | 查询路由、结果合并与排序 |
| `match` | 匹配引擎：规范化、命中等级、拼音 |
| `index` | 文件索引：扫描、存储、快照、监听 |
| `apps` | 已安装应用的搜索 |
| `actions` | 对结果的操作：打开、显示、复制、终端、废纸篓 |
| `web` | 网页搜索关键字 |
| `commands` | 自定义命令 |
| `calc` | 计算器 |
| `history` | 使用频率、收藏、最近使用 |
| `settings` | 设置的存储和设置窗口 |
| `onboarding` | 首次启动引导 |
| `permissions` | macOS 授权检查与引导 |
| `update` | 自动更新与更新通道 |
| `i18n` | 词条和翻译 |
| `tray` | 托盘图标和菜单 |
| `hotkey` | 全局热键 |
| `release` | 版本号、CHANGELOG 和发布提交 |
| `ci` | CI 和发布工作流 |
| `deps` | 依赖升级 |
| `tools` | `tools/` 下的开发工具 |
| `docs` | 文档 |

### 本地校验

每个克隆启用一次提交钩子：

```sh
git config core.hooksPath .githooks
```

之后每次 `git commit` 都会运行 `go run ./tools/commitlint`。也可以手动检查：

```sh
go run ./tools/commitlint -message "feat(search): add pinyin initials matching"
go run ./tools/commitlint -range origin/main..HEAD   # 推送前检查分支上的提交，按 CI 的规则
```

## 分支与 PR

- `main` 受保护：只能通过 PR 合并，CI 全部通过才能合并，只允许 squash merge。PR 标题就是 squash 后的提交信息，所以它也要符合「提交规范」，CI 会检查。
- 分支名用 `<type>/<简短描述>`，例如 `feat/pinyin-initials`、`fix/junction-loop`。
- 一个 PR 只做一件事。重构和行为变更分开提交、分开 PR。
- PR 描述按 `.github/pull_request_template.md` 填写：为什么改、改了什么、怎么验证的。没有在 macOS 或 Windows 上验证的，要写明。
- 合并前用 `git rebase -i --autosquash origin/main` 压掉 `fixup!` 提交；分支落后时用 rebase 跟上 `main`，不要把 `main` merge 进分支。
- CI（`.github/workflows/ci.yml`）检查：
  - **Lint**：`gofmt`、三个平台的 `go vet`、`go tool mygo vet .`、`staticcheck`、`go mod tidy -diff`、`actionlint`。
  - **Test**：macOS、Windows、Linux 上的 `go test ./...`，Linux 上再交叉编译三个平台。
  - **Commit messages**：PR 标题和 PR 里的每一条提交；推送到 `main` 时检查推送的提交。
- 工作流的权限默认只有 `contents: read`。PR 标题等用户可控的内容只通过环境变量传给脚本，不直接写进 `run:`，防止脚本注入。

## 版本与发布

- 版本号遵循 SemVer：正式版 `X.Y.Z`，beta 是 `X.Y.Z-beta.N`。版本号只增不减、不重复使用，已经发布的 release 不删除。
- beta 只用于还没发布正式版的 `X.Y.Z`，编号从 1 开始连续。`tools/release` 检查这些规则。
- 发版在 `main` 上进行，已跟踪的文件不能有未提交的修改：

  ```sh
  go run ./tools/release --dry-run 0.2.0-beta.1   # 预览：要写入的 CHANGELOG 段落和要执行的 git 命令，不改任何东西
  go run ./tools/release 0.2.0-beta.1             # 写 CHANGELOG.md，改 mygo.json 的版本，提交 chore(release): v0.2.0-beta.1，打附注 tag
  go run ./tools/release notes 0.2.0-beta.1       # 输出这个版本的 CHANGELOG 段落，CI 用它写 release 说明
  ```

  工具不推送，只打印推送命令 `git push --atomic origin main v<版本>`。推送 tag 会触发发布，要先征得维护者同意。发布提交只改 `CHANGELOG.md` 和 `mygo.json`，由维护者直接推送到 `main`，所以 `main` 的保护规则要允许维护者绕过 PR。
- CHANGELOG 的段落标题是 `## [0.2.0-beta.1] - 2026-05-01`，`mygo build` 从中取出更新窗口显示的更新说明。beta 收录上一个 tag 之后的提交；正式版收录上一个正式版之后的提交，因此包含其间各个 beta 的内容。
- 只有 `feat`、`fix`、`perf` 和破坏性变更会写进 CHANGELOG，按 Breaking Changes、Features、Bug Fixes、Performance 分组，每条带上 scope。用户会读到这些 subject，所以要写给用户看。
- 不要手改 `mygo.json` 的版本号和 CHANGELOG 里已有的段落；写错了就发下一个版本。
- 推送 `v*` tag 会触发 `.github/workflows/release.yml`：
  1. **prepare**：检查 tag 和 `mygo.json` 的版本一致，`mygo.json` 有 `updates` 配置，secret `MYGO_UPDATER_PRIVATE_KEY` 存在；用 `tools/release notes` 取出更新说明，建一个草稿 release，beta 标为 prerelease。
  2. **build**：macos-latest 上构建 `darwin/arm64,darwin/amd64`，ubuntu-latest 上装好 NSIS 后交叉构建 `windows/amd64,windows/arm64`，都用 `go tool mygo build -upload` 把安装包、更新包和增量更新传到草稿里。macOS 构建完用 `codesign --verify --strict` 检查签名。
  3. **publish**：beta 直接发布为 prerelease，只有打开 beta 开关的用户收到；正式版要等 `stable-release` 环境的审批人批准，才发布为 latest，所有用户都会收到。
- 手动运行 release 工作流（workflow_dispatch）是演练：用 `mygo.json` 里的版本构建两个平台，把安装包存为这次运行的 artifacts，不建 release，也不生成更新包。
- 只有 `release.yml` 的 job 有 `contents: write` 权限；secrets 只传给用到它们的步骤。

## 签名与密钥

做法、验证记录和换证书的后果见 `docs/signing.md`。

- **更新密钥**：`go tool mygo keygen` 生成。私钥只放在维护者的密码管理器和 secret `MYGO_UPDATER_PRIVATE_KEY` 里；公钥写在 `mygo.json` 的 `updates.publicKey`。私钥丢失，已安装的应用就再也收不到更新。
- **macOS**：用 `scripts/macos-selfsigned-cert.sh` 生成的固定自签名证书 "Quicklaunch Self-Signed" 签名。macOS 按证书认应用，授权在更新后保留。不要更换证书，换了之后所有用户的授权都会丢失一次。没有证书的 secrets 时，CI 退回 ad-hoc 签名。
- **Windows**：暂不签名，SmartScreen 会提示。
- **agent 不经手密钥**：不生成、不读取、不打印私钥、证书和密码，也不设置 secrets；需要时请维护者操作。

| Secret | 内容 | 没有时 |
|---|---|---|
| `MYGO_UPDATER_PRIVATE_KEY` | 更新密钥的私钥 | 发布失败 |
| `MACOS_CERTIFICATE`、`MACOS_CERTIFICATE_PASSWORD`、`MACOS_SIGNING_IDENTITY` | p12 的 base64、它的密码、证书名 | ad-hoc 签名，用户每次更新后要重新授权 |
| `APPLE_ID`、`APPLE_TEAM_ID`、`APPLE_APP_PASSWORD` | 预留：有 Developer ID 后公证用 | 不公证 |
| `WINDOWS_CERTIFICATE`、`WINDOWS_CERTIFICATE_PASSWORD` | 预留：.pfx 的 base64 和密码 | 不签名 |

## 平台差异

| | macOS | Windows |
|---|---|---|
| 常驻位置 | 菜单栏的模板图标；没有 Dock 图标（`LSUIElement`、`ActivationPolicyAccessory`） | 通知区域；没有任务栏按钮 |
| 默认热键 | `⌥⇧Space`，被占用时 `⌘⌥⇧Space`。系统不报告和其他应用的冲突 | `Alt+Space`，依次回退到 `Alt+Shift+Space`、`Ctrl+Alt+Space`。冲突时注册失败 |
| 应用的组合键 | Command（`theme.Primary`） | Control |
| 默认索引 | 主目录和 `/Volumes` 下的本地卷，监听 `/Volumes` 处理插拔 | `GetLogicalDrives` 里的固定磁盘，每次唤出面板重新枚举。NTFS 盘符根在有管理员权限时直接读 MFT 并用 USN Journal 跟随（见下），其余用目录遍历和 `ReadDirectoryChangesW` |
| 默认排除 | `~/Library`、`~/.Trash`、`~/go/pkg/mod`，以点开头的和带 `UF_HIDDEN` 的项 | `%SystemRoot%`、`%ProgramData%`、`%USERPROFILE%\AppData`，各盘的 `$Recycle.Bin`、`System Volume Information` 等，带隐藏或系统属性的项。`Program Files` 不排除 |
| 链接 | 不跟随符号链接 | 不进入 junction 和符号链接，OneDrive 的云文件占位符照常索引。从 MFT 列出时，没有子项的重解析目录跳过，有重解析属性的文件照常索引（文件符号链接会出现在结果里） |
| NTFS 快速索引 | 无 | 设置里的开关（`Index.NTFS`）允许应用请求管理员权限：每次启动弹一次 UAC，启动自身的提权副本（`--ntfs-helper`）读卷，主进程保持未提权。已经以管理员运行的进程直接读，与开关无关。标准账户、拒绝 UAC、非 NTFS、没有 Journal、读不了卷的所有情况都退回目录遍历，行为与没有这个功能时完全相同 |
| 授权 | 桌面、文稿、下载和外接磁盘要用户允许（完全磁盘访问或逐个文件夹）；没允许时只索引它们的名字，不读取内容，以免后台弹出询问 | 没有 |
| 在终端中打开 | `open -a <终端应用> <目录>` | `wt.exe -d <目录>`；没有 Windows Terminal 时，在目录里启动 `cmd.exe` |
| 签名 | 固定的自签名证书 | 不签名 |
| 构建 | 签名和 DMG 需要 macOS runner | 在 Ubuntu 上交叉构建，NSIS 制作安装包 |

- 平台相关的代码按文件名拆成 `_darwin.go`、`_windows.go` 和 `_other.go`，Linux 只要求能编译、单元测试能通过。
- NTFS 快速索引的设计、权限模型和排错在 `docs/ntfs.md`。提权代理只回答 `Journal`、`Enumerate`、`Read` 三个只读请求，经只给当前用户的命名管道，用启动时给的 32 字节密钥做双向 HMAC 握手，并校验对端的进程 id；它随应用退出而退出。不要让它做别的事，也不要给它加请求。
- 测试在三个系统上都跑。macOS 和 Linux 的路径用 `path` 拼接和切分（总是斜杠），本机路径用 `filepath`：在 Windows 上，`filepath` 会把 macOS 的路径拼成反斜杠。
- 系统自带的程序按绝对路径执行（macOS 的 `/usr/bin/open`），以免 `PATH` 里排在前面的同名程序顶替它。

## 完成任务前的检查清单

提交前在仓库根目录逐条运行，全部通过（CI 会再检查一遍）：

```sh
gofmt -l .                                                    # 应无输出
go vet ./... && GOOS=windows go vet ./... && GOOS=linux go vet ./...
go tool mygo vet .
go tool staticcheck ./...
go tool mygo i18n check -generated .
go mod tidy -diff
go tool actionlint
go test ./...
go test -race ./internal/index/... ./internal/match/... ./internal/search/...
scripts/e2e-smoke.sh                                          # 改了界面或启动流程时，在 macOS 上
```

然后确认：

- 提交信息符合「提交规范」，`go run ./tools/commitlint -range origin/main..HEAD` 通过。
- 新的界面文字英文和简体中文都有，`generate` 后的 `catalog_gen.go` 一起提交。
- 行为变了的，AGENTS.md、README.md 和 `docs/` 同步改了。
- 在 macOS 上按任务的演示步骤验证过；涉及 Windows 的，写明需要在 Windows 真机上验证。
