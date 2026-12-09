# NTFS 快速索引

Windows 上，固定磁盘的盘符根（如 `C:\`）可以不逐个文件夹遍历：直接读 NTFS 卷的文件表（MFT）建索引，再用更改日志（USN Journal）跟随变化。遍历一块有上百万个文件的磁盘要几分钟，这条路的目标是几秒列完文件表，新建、重命名和删除的文件在一秒左右出现在结果里。

读卷要管理员权限，而应用本身不以管理员身份运行，因为它打开的程序会继承权限。所以这个功能在设置里是一个开关，默认关闭：打开后每次启动弹一次 UAC，同意后应用启动自己的提权副本（`quicklaunch.exe --ntfs-helper …`，下文叫"代理"），由代理读卷，经命名管道把结果交给主进程。已经以管理员身份运行的进程直接读卷，不弹窗，也不看开关。

哪一步做不到（没有权限、拒绝了 UAC、不是 NTFS、没有更改日志、代理停了），这个盘符根就退回目录遍历加 `ReadDirectoryChangesW`，行为与没有这个功能时完全相同。

## 结论

- **没有在 Windows 真机上验证过。** 调用系统的代码（`internal/ntfs` 里的 `*_windows.go` 和 `tools/ntfsprobe`）只做过 `CGO_ENABLED=0` 的交叉编译、`go vet` 和 `staticcheck`，没有运行过。文末的清单列出要在真机上确认的每一项，结果栏都是"待验证"。
- 其余的逻辑都在 `ntfs.Device` 后面，在 macOS 和 Linux 上对着内存里的假卷 `ntfstest.Volume` 测试：记录的解析、分页、取消、错误映射，MFT 建库，日志跟随，压缩和恢复，代理的管道协议，设置窗口。假卷按字节回答四个控制码，解析器读到的是真实布局的字节。
- 快照格式升到版本 3，文件名仍是 `index-v1.bin`。旧版本的快照不读，所有根重新扫描一次。
- 新增一个依赖：`github.com/Microsoft/go-winio` v0.6.4（MIT，纯 Go），用来建命名管道。它要求 `golang.org/x/sys` v0.49.0，所以后者从 v0.48.0 升了一版。
- CI 的 `windows-latest` 预计以管理员身份运行测试（没有核实）。若是，`volume_windows_test.go` 和 `helper_windows_test.go` 会在那里真正运行，那是 Windows 调用第一次被真实执行：看它的日志里有没有 `SKIP`、有没有失败，再决定信不信。

## 什么时候用哪种读法

每个盘符根在建库和重新列出时选一次（`internal/ntfs/provider_windows.go`）：

| 情形 | 读法 | 设置里的状态行 |
|---|---|---|
| 不是固定磁盘（U 盘、网络盘），或不是 NTFS | 遍历 | 不显示 |
| 进程已提权 | 直接读卷，不弹窗，与开关无关 | 正在从磁盘的文件表读取 |
| 开关关闭 | 遍历 | 不显示 |
| 开关打开，令牌是受限的（分离令牌的管理员） | 启动代理，每次启动弹一次 UAC | 正在从磁盘的文件表读取 |
| 开关打开，标准账户（UAC 要另一个账户的凭据） | 遍历，不弹窗：提权后是另一个身份，文件和权限都不是这个用户的 | 此账户无法授予管理员权限 |
| UAC 被拒绝，或两分钟没人回答 | 遍历。这次启动不再问；关闭再打开开关后重新问 | 管理员权限被拒绝 |
| 卷没有更改日志 | 这个根遍历。应用不创建日志，那会改动卷 | 有的磁盘没有更改日志 |
| 代理没能启动，或中途结束 | 遍历。不再弹 UAC；关闭再打开开关后重试 | 读取磁盘的辅助进程已停止 |

关闭开关不会立刻结束代理：应用不再调用它，它在没有调用的两分钟后自己退出。退出得"正常"（退出码 0）的代理，下次需要时会再启动，也就是再弹一次 UAC。

## 设计

### 分层

```
internal/ntfs                 读 NTFS 卷
  usn.go                      USN 记录的解析（V2、V3）和控制码的请求，所有系统都编译
  device.go                   Device（DeviceIoControl 的抽象）和它之上的 Source：分页、取消、错误映射
  source.go                   Source、Provider、Resetter、Restricted 和错误
  volume_windows.go           真实的 Device：重叠 I/O，每次调用单独用 CancelIoEx 取消
  provider_windows.go         选直接读还是走代理
  proto.go serve.go client.go 代理的管道协议、服务端、客户端
  helper*.go launcher_windows.go shellexec_windows.go   代理的参数、运行和启动
  gate.go                     "只问一次"的状态
  ntfstest/                   内存里的假卷、假的 Provider、测试推进的时钟
internal/index
  ntfs.go                     从记录建基础 segment
  overlay.go                  不可变的增量层
  tail.go                     跟随日志：读、攒批、应用
  compact.go                  压缩、从快照恢复
  visible.go                  用户列不了的文件夹
```

索引只认 `ntfs.Source` 和 `ntfs.Provider`，不知道卷是直接读的，还是经代理读的。

### 建库

- `Enumerate` 用 `FSCTL_ENUM_USN_DATA`（`MFT_ENUM_DATA_V0`，起点 0，`HighUsn` 取最大）每次取 1 MiB 记录，按记录号的顺序回调。名字是共用缓冲区的视图，不为每条记录分配字符串。
- `index/ntfs.go` 把记录收进不含指针的平铺数组（参考号、父参考号、属性、安全描述符号、名字），GC 不扫描它们，再转成和遍历同样布局的前序树：每个文件夹后面紧跟它的全部后代，`end` 指向子树末尾。搜索的代码不知道 segment 是怎么来的。
- 与遍历一致的规则：记录号小于 24 的元文件（`$MFT`、`$LogFile` 等）不出现，根目录（记录 5）除外；以点开头的名字和带隐藏或系统属性的项，在设置里没打开"隐藏文件"时跳过；被排除的名字和文件夹，连同里面的一切跳过。
- 重解析点：没有子项的重解析目录（junction、挂载点、目录符号链接）跳过；有子项的（OneDrive 的文件夹）照常索引；有重解析属性的文件照常索引，所以**文件符号链接会出现在结果里，遍历时不会**。文件表枚举不沿目录往下走，所以不会有循环。
- 孤儿：父文件夹不在列表里，或父的序列号与记录对不上（记录被复用了）的条目丢掉。硬链接只出现一个名字，要等对账补上偏差。

### 跟随

- 每个 NTFS 根有一个 goroutine 阻塞地读日志（`Read(wait=true)`），只要结构性的变化：创建、删除、重命名、属性、权限，不含数据写入。结束它靠 `CancelIoEx` 取消这一个请求，不靠请求自带的超时：重叠句柄会忽略 `Timeout`。
- 另一个 goroutine 攒批：250 ms 没有新变更，或第一条之后过了 1 s，或攒够 10,000 条，就应用。解压十万个文件这样的洪水按每批最多一万条应用，搜索不受影响。
- 一批里同一个参考号取最后的状态；只有 `RenameOld` 的记录跳过，紧随其后的 `RenameNew` 带来新名字，批次边界落在两者之间时，旧名字不会闪一下消失；文件排在它的文件夹之后应用。
- 应用的结果是一个新的增量层（overlay），与旧的并存，原子地发布，搜索不加锁。overlay 是基础 segment 上的"已删除"位图，加上新增条目自己的 segment。被重命名或移动的文件夹，连同子树复制到新条目之下，所以路径靠沿父指针找，没有"改名表"。
- 游标在批次应用并发布之后才前移。同样的变更应用两次结果不变，因为日志是从列表开始之前的位置读起的。
- 从没被索引过的范围里移进来的文件夹（没有 `Create` 记录，又不认识），里面的内容没人列过：这个根重新列出一次。

### 压缩、恢复、对账

- overlay 的分量（新增的条目加上基础 segment 里已死的条目）超过 `max(5000, 基础条目数/50)` 时，后台把它折进新的基础 segment。折出来的 segment 与对同一个卷重新列出的结果逐条相同，测试以此为准。同一个根同时只压缩一次，期间到来的批次在压缩完成后重放。
- 保存快照之前先压缩，所以快照里没有 overlay。退出时在本地压缩，不发布。
- 快照里每个 NTFS 根带日志 ID、卷序列号、游标和每个条目的参考号。启动时核对：日志 ID 和卷序列号与快照相同，游标在日志现有的范围内（`First` 到 `Next`）。都对，就从游标补读；有一项不对（日志被删了又建，换了卷，游标过期）或者日志没开，就静默地重新列出。读不了卷（没有权限）时，和遍历建的快照一样，对照磁盘做深度刷新。
- 对账（`Config.Reconcile`，应用设为 6 小时，以及显式的 `Reconcile()`）对 NTFS 根的含义是重新列出，补上日志里漏掉的和硬链接的偏差。
- 读日志失败、游标丢失（日志被删、日志 ID 变了、位置过期）：保留当前内容，重新列出整个根，至多一分钟一次。这时如果读不了卷（比如代理没了），这个根就改用遍历和监听。

### 内存和性能

假卷上的基准，Intel Mac（2.9 GHz，12 线程），100 万个条目，记录在提交 `d65aa9f` 的说明里，不作为通过条件：

| 基准 | 结果 | 目标 |
|---|---|---|
| `BenchmarkBuildMFT1M` 记录到 segment | 0.61 到 0.66 s | 5 s CPU 内（读文件表本身是磁盘时间，只有 Windows 真机说得清） |
| 每个条目占用 | 122.4 字节（遍历建的 segment 是 98） | 100 万条小于 150 MB |
| `BenchmarkApply1K` 应用 1000 条变更 | 1.7 ms；overlay 有 15,000 条时 4.0 ms | |
| `BenchmarkSearch1MWithOverlay` 一次搜索 | 13 到 19 ms（没有 overlay 时 12 到 19 ms） | p95 小于 30 ms |
| `BenchmarkCompact1M` 压缩 | 119 ms | 500 ms 内 |

## 权限模型

### 代理做什么，不做什么

代理只回答三个只读请求：`Journal`（日志现在的位置）、`Enumerate`（列文件表）、`Read`（读某个位置之后的变更），都只针对盘符的卷。它不打开任何文件，不读文件内容，不运行读文件表和日志以外的控制码。**不要给它加请求。** 提权进程每多一个请求，就多一份攻击面；要加，先改这一节。

### 启动

- 应用调 `ShellExecuteExW`（动词 `runas`）启动自己，命令行是 `--ntfs-helper <管道名> <密钥> <应用的进程号>`。管道名是 `quicklaunch-ntfs-` 加 12 个随机字节的十六进制，密钥是 32 个随机字节的十六进制，每次启动代理都重新生成。代理对命令行很严格：不是应用生成的那种格式，就什么都不做就退出。
- 用自己的 `ShellExecuteExW`，是因为 `x/sys` 的 `ShellExecute` 丢掉了错误码，而"用户拒绝"（`ERROR_CANCELLED`）要认得出来，还要拿到代理的进程句柄。它在单独的 goroutine 里等用户回答，最多两分钟，不碰主线程。
- `main.go` 在 `RequestSingleInstanceLock` 之前处理 `--ntfs-helper`，所以代理不建窗口和托盘图标，也不和主实例抢单实例锁。
- 代理在这些情况下退出：应用退出（等应用的进程句柄）；管道出错；启动后 30 秒内应用没有连上来；最后一个调用结束后两分钟。它还检查父进程运行的是同一个可执行文件，不为随便哪个声称自己是父进程的进程服务。

### 管道

- 管道名 `\\.\pipe\quicklaunch-ntfs-…`。安全描述符是 `D:P(A;;GA;;;<当前用户的 SID>)S:(ML;;NW;;;ME)`：受保护的 DACL，只有当前用户有权访问；完整性标签设为中，只拒绝比它低的进程（沙箱里的程序）写入。要标成"中"，是因为管道由高完整性的代理创建，默认标签是高，中完整性的应用就写不进去。`go-winio` 拒绝远程客户端。
- 每个调用是一个独立的连接，一个请求，一个或多个回答帧。结束一个调用靠关闭它的连接，所以一个等日志的读不会挡住别的调用。帧最长 4 MiB，超过的在分配内存之前就拒绝；帧里的计数和长度不能超过剩下的字节数。
- 握手是双向的 HMAC-SHA256：代理先发一个 nonce，应用回自己的 nonce 和 `HMAC(密钥, "client", 两个 nonce)`，代理验过后回 `HMAC(密钥, "server", 两个 nonce)`。两边都证明自己有密钥，答案不能被重放。握手 5 秒，请求 10 秒，写一帧 30 秒。
- **不要把命令行当秘密。** 同一个用户的进程可能读到代理的命令行，所以密钥只是第二道防线。第一道是进程号：代理用 `GetNamedPipeClientProcessId` 核对每个连接的对端是启动它的那个应用；应用用 `GetNamedPipeServerProcessId` 核对管道是代理自己建的，所以抢先建同名管道的程序也不会收到应用的请求。

### 用户看不到的文件夹

代理有管理员权限，文件表里有所有账户的文件夹，而用户自己遍历是看不到它们的。对经代理读的根（`ntfs.Restricted`），索引问文件系统：用户能不能列这个文件夹。每个安全描述符号只问一次（同一块盘上的文件夹共用几千个描述符），用户列不了的文件夹，连同里面的内容，不进列表，日志的变更也一样。安全描述符号是 0 的文件夹逐个问。只有确定的答案（可以，或权限不够）才会记下来。

已知的剩余风险：这个过滤发生在主进程里，不在代理里。能在主进程里执行代码的同用户攻击者，可以经管道向代理要整块磁盘的文件名和属性（不含内容），包括其他账户文件夹里的名字。这比他本来能做的多一点，但他要先在主进程里执行代码。

### 不记录什么

日志只记错误码和计数，不记文件名。`tools/ntfsprobe` 不解码也不打印文件名。

## 探测

`tools/ntfsprobe` 在真机上只读地试每个固定磁盘：能不能打开卷、四个控制码给什么、等日志的读是不是一直挂着、取消要多久、不提权的读日志控制码（`FSCTL_READ_UNPRIVILEGED_USN_JOURNAL`，函数号 234，即 `0x000903ab`）行不行。

```sh
go run ./tools/ntfsprobe              # 以当前用户运行，保存输出
go run ./tools/ntfsprobe -full        # 再计时列出整个文件表；要在提权的终端里运行，保存输出
go run ./tools/ntfsprobe -drive C
```

两次的输出都留下来，连同 Windows 的版本号（`winver`）、账户类型和 UAC 设置。要看这些行：

| 输出 | 期望 | 不是这样意味着什么 |
|---|---|---|
| `process: elevated=… token=…` | 普通终端 `limited`（分离令牌的管理员）或 `default`（标准账户），提权终端 `full` | 令牌类型不对，`Provider` 的分支选错 |
| `open with access 0 / GENERIC_READ` | 不提权时 `error 5`，提权时 `ok` | 不提权就能打开，说明这台机器上不需要代理 |
| `query journal`、`read journal from its end` | 提权时 `ok`，到末尾读回 8 字节（没有新变更） | 控制码的请求布局有错 |
| `read journal with another id`、`from a position that is no record` | 错误码是 87、1179、1178 或 1181，都映射成"游标丢失" | 出现别的码，就是 `mapJournalError` 漏了一种 |
| `read that waits: still outstanding after 3 s` | 一直挂着 | 若自己返回了 8 字节，说明请求的超时起了作用，等待的写法要改 |
| `cancel: the read ended … ms after it` | 100 ms 以内 | 关闭应用和换设置会拖 |
| `first page: … security ids` | 有不为 0 的安全描述符号，种类是几千以内 | 全是 0，可见性过滤就退回逐个文件夹探测，列出会慢得多 |
| `listed the whole file table: … records/s` | 与 5 s 的目标比 | 换算出列 100 万条要多久 |
| `read journal unprivileged` | 只是记录：应用不用它 | |

## 排错

- 状态行显示"有的磁盘没有更改日志"：在提权的终端里运行 `fsutil usn queryjournal C:`。日志没开时报"The volume change journal is not active"（错误 1179）。系统盘一般开着，数据盘不一定。应用不创建日志，因为那会改动卷；要开的话是管理员自己的决定：`fsutil usn createjournal m=<最大字节数> a=<增量字节数> D:`。
- 看卷是不是 NTFS：`fsutil fsinfo volumeinfo C:`。
- 状态行显示"管理员权限被拒绝"或"辅助进程已停止"：关闭再打开设置里的开关，会重新问。要查原因，看日志。日志在 `%AppData%\Quicklaunch\logs\quicklaunch.log`（开发版是 `Quicklaunch Dev`）；`QUICKLAUNCH_LOG=debug` 打开调试日志。

  | 日志里的消息 | 意思 |
  |---|---|
  | `administrator rights for the NTFS helper were declined` | 用户拒绝，或两分钟没回答 |
  | `the NTFS helper did not start` | 启动失败，`err` 里有原因 |
  | `the NTFS helper ended, drives are walked until the setting is turned off and on` | 代理以非 0 的退出码结束，比如被任务管理器结束 |
  | `a pipe of the helper's name is made by another process` | 管道的建立者不是应用启动的那个进程。如果每次都这样，说明 `ShellExecuteExW` 给的进程号不是代理，见下文的假设 |
  | `a client of the helper was refused`（调试） | 代理拒绝了一个连接：进程号不对，或握手失败 |
  | `reading a volume's file table failed, walking its folders` | 读文件表出了意料之外的错，这个根改用遍历 |
  | `following a volume's journal failed, listing it again` | 日志失败，`lost=true` 是游标丢了 |
  | `the volume's journal does not hold the snapshot's position, listing it again` | 启动时快照的游标过期，重新列出 |
  | `index root scanned`（`ntfs=true`） | 一个根列完了，带条目数和耗时 |

- 杀毒软件可能拦截提权代理打开卷句柄。这时的现象和"读不了卷"一样，退回遍历。
- 开机自启时每次都会弹 UAC。用计划任务可以免去，但需要一次提权和卸载钩子，这一版不做。

## 宿主怎么接入

`index.New(index.Config{…})` 里和这个功能有关的字段：

| 字段 | 作用 |
|---|---|
| `Volumes ntfs.Provider` | 打开盘符根的卷。`nil` 时所有根都遍历。应用传 `ntfs.NewProvider()`，测试传 `ntfstest.NewProvider()` |
| `Clock index.Clock` | 变更攒批和"过一会儿重新列出"用的时钟，`nil` 是系统时钟。测试传 `ntfstest.NewClock()`，用 `BlockUntil` 等索引设好计时器再 `Advance` |
| `Probe func(path string) error` | 为经代理读的根判断用户能不能列一个文件夹，`nil` 是真的去打开它。测试用它造"别的账户的文件夹" |
| `Reconcile time.Duration` | 对 NTFS 根是重新列出整个根的间隔 |

`index.Options.NTFS` 是用户的开关（`settings.Index.NTFS`，`internal/app` 只在 Windows 上设它）。`Index.Configure` 在它变化时：打开，重新列出此前因为没有权限而遍历的根，并让 `Provider` 忘掉用户的"不"（`ntfs.Resetter`）；关闭，把经代理读的根降级（压缩、停掉跟随、对照磁盘深度刷新、重新监听），已经提权的进程自己读的根不动。`Index.Status().NTFS` 给设置窗口的状态行：`NTFSOff`、`NTFSOn`、`NTFSDeclined`、`NTFSStandardUser`、`NTFSNoJournal`、`NTFSLost`，`internal/app` 把它们映射成 `prefs.NTFSState`，`prefs` 不依赖 `index`。

## 没有验证的假设

下面每一条都是写代码时的判断，没有一条在 Windows 上试过。表里写的是不成立时的后果，以及怎么确认。

| 假设 | 不成立时 | 怎么确认 |
|---|---|---|
| `ShellExecuteExW` 返回的进程句柄就是提权后的代理进程 | 应用核对管道对端的进程号总是对不上，永远连不上代理，状态行显示"辅助进程已停止" | 清单第 3 项，对照任务管理器里的进程号和日志 |
| 中完整性的应用连得上高完整性的代理建的管道（标签 `S:(ML;;NW;;;ME)`） | 同上，连接被拒绝 | 清单第 3 项 |
| `go-winio` 服务端的连接能用 `Fd()` 调 `GetNamedPipeClientProcessId` | 代理拒绝每一个连接 | 清单第 3、13 项；`TestPipeHelperAnswersTheApp` |
| 不提权的进程打不开卷 | 不会坏，只是不需要代理 | `ntfsprobe` |
| `FSCTL_ENUM_USN_DATA` 的分页：起点不含自身，记录按记录号顺序 | 重复或漏记录；记录号不前进时 `Enumerate` 报错而不是死循环 | `ntfsprobe -full`，对照遍历的结果 |
| 文件表枚举返回的 `SecurityId` 有值 | 全是 0 时，可见性过滤逐个文件夹探测，列出变慢，结果仍对 | `ntfsprobe` 的 `first page` 行 |
| `CancelIoEx` 在 100 ms 内结束一个挂着的读 | 关闭应用、换设置时拖一下 | `ntfsprobe` 的 `cancel` 行 |
| 记录里父文件夹的序列号与文件夹自己的一致 | 一致性不成立时，条目被当成孤儿丢掉，文件缺失 | 清单第 15 项，两种读法的条目数对照 |
| 一个文件只在枚举里出现一次，用它的一个名字（硬链接） | 另外的名字搜不到，直到对账 | 清单第 15 项 |
| 有子项的重解析目录（OneDrive）正常，没有子项的才是 junction 或链接 | 云文件夹缺失，或 junction 被索引成重复的树 | 清单第 15 项 |

## 在 Windows 上要验证的

Windows 10 和 11 各做一轮。每项填日期、系统版本和结果；没做的不要填。

| # | 步骤 | 期望 | 结果 |
|---|---|---|---|
| 1 | 不提权，开关关闭 | 与没有这个功能时一致：遍历建库，状态行不显示，没有 UAC | 待验证 |
| 2 | 以管理员身份运行应用 | 不弹 UAC；日志里 `index root scanned` 带 `ntfs=true` 和耗时；新建、重命名、删除文件在一秒左右出现在结果里 | 待验证 |
| 3 | 不提权，打开开关，UAC 点"是" | 几秒内建好；状态行"正在从磁盘的文件表读取"；任务管理器里有两个 `quicklaunch.exe`，主进程未提权，代理已提权；日志里没有 `a pipe of the helper's name…` | 待验证 |
| 4 | 打开开关，UAC 点"否" | 遍历照常工作；状态行"管理员权限被拒绝"；这次启动不再弹；关闭再打开开关后弹一次 | 待验证 |
| 5 | 打开开关，UAC 不理会（两分钟） | 同第 4 项 | 待验证 |
| 6 | 标准账户上打开开关 | 不弹 UAC；状态行"此账户无法授予管理员权限" | 待验证 |
| 7 | 在任务管理器里结束代理 | 应用不崩溃，搜索照常；状态行"读取磁盘的辅助进程已停止"；不再弹 UAC | 待验证 |
| 8 | 退出应用 | 代理随之结束 | 待验证 |
| 9 | 关闭开关 | 应用不再调用代理；两分钟后代理退出 | 待验证 |
| 10 | 休眠后恢复 | 索引仍然正确：休眠期间改的文件搜得到 | 待验证 |
| 11 | 测试机上 `fsutil usn deletejournal /d C:`（会影响依赖日志的备份和搜索索引，只在测试机上做） | 应用不崩溃，不弹 UAC，静默重新列出；至多一分钟一次 | 待验证 |
| 12 | 解压一个有十万个文件的压缩包 | 搜索不卡；变更按每批最多一万条应用；压缩在后台完成 | 待验证 |
| 13 | 代理运行时，用同一用户的另一个进程（如 PowerShell 的 `NamedPipeClientStream`）连管道 | 能打开管道，但代理马上关闭连接；`QUICKLAUNCH_LOG=debug` 下有 `a client of the helper was refused` | 待验证 |
| 14 | 另一个账户的用户目录里放一个文件，在这个账户下搜它的名字 | 不出现 | 待验证 |
| 15 | 同一块盘，开关关闭和打开各建一次库，对照条目数 | 相同，或差别能用已知规则解释（硬链接、文件符号链接、OneDrive、用户列不了的文件夹） | 待验证 |
| 16 | 提权的终端里 `go test ./internal/ntfs/`；普通终端里再跑一次 | 提权时 `volume_windows_test.go`、`helper_windows_test.go` 不被跳过，全部通过；不提权时 `TestNotElevatedCannotOpenAVolume` 通过 | 待验证 |
| 17 | 热键到面板出现 | 小于 50 ms，不因代理变慢 | 待验证 |
| 18 | `ntfsprobe` 提权和不提权各一次 | 输出存档，与上面"探测"一节的期望对照 | 待验证 |
