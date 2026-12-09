# 签名与密钥

Quicklaunch 的发布要用到两样东西：给更新包签名的更新密钥，和给 macOS 应用签名的证书。它们都只保存在密码管理器和 GitHub secrets 里，不进仓库（`.gitignore` 已经挡住 `*.key`、`mygo-update.*`、`*.p12`、`*.pfx`、`*.cer`）。

## 结论

- **macOS 用一张固定的自签名证书签名。** `go tool mygo build -sign "Quicklaunch Self-Signed"` 直接用这张证书签名，不需要 `macos.signCommand`。证书不用设为受信任：`security find-identity` 把它列为 `CSSMERR_TP_NOT_TRUSTED`，`codesign` 照样签名，`codesign --verify --strict` 也能通过。
- **授权能跨版本保留。** macOS 的隐私授权（完全磁盘访问、逐个文件夹的授权）按应用的 designated requirement 认应用。用这张证书签名后，它是 `identifier "io.github.carloscage2026.quicklaunch" and certificate leaf = H"<证书的 SHA-1>"`，只由 identifier 和证书决定，所以每个版本都相同。ad-hoc 签名的 designated requirement 是 `cdhash H"…"`，每次构建都不同，macOS 会把每个新版本当成另一个应用，更新后授权就失效了。
- **首次打开仍会被 Gatekeeper 拦截。** 证书不是 Apple 签发的，应用也没有公证。用户第一次打开时，到"系统设置 > 隐私与安全性"点"仍要打开"。应用自己下载安装的更新不带隔离标记（quarantine），不会再经过这一步。
- **Windows 不签名。** SmartScreen 会提示"Windows 已保护你的电脑"，点"更多信息 > 仍要运行"。

验证记录（2026-12-09，macOS 13.7.8，x86_64，MyGo v1.0.0-beta.7）：

| 检查 | 结果 |
|---|---|
| `scripts/macos-selfsigned-cert.sh` 生成证书、导入临时钥匙串、用它签名 | 通过，用户的钥匙串搜索列表恢复原样 |
| 用一张临时证书 `mygo build -sign … -skip-dmg` 构建 0.1.0 和 0.1.1 | 都签名成功，带 hardened runtime 和时间戳 |
| `codesign --verify --strict --deep` | 两个版本都通过 |
| `codesign -d -r -` | 两个版本的 CDHash 不同，designated requirement 相同 |
| 对照：`-sign -`（ad-hoc）构建同样两个版本 | designated requirement 是各自的 `cdhash`，不相同 |
| 启动签名后的 0.1.0 | 正常运行：建立索引、列出应用 |
| 授权在替换版本后仍保留 | **待用户在自己的 Mac 上确认**，步骤见下文 |

macOS 13 的 `ditto` 没有 `--noclone`，在这样的系统上 `mygo build` 制作 DMG 会失败，本地构建时加 `-skip-dmg`。CI 的 macos-latest 不受影响。

## 生成和备份证书

只做一次，在自己的 Mac 上：

```sh
scripts/macos-selfsigned-cert.sh -o ~/Desktop
```

脚本生成有效期 10 年、用途为代码签名的证书 "Quicklaunch Self-Signed"，导出成 `quicklaunch-signing.p12`，再把它导入一个临时钥匙串，确认 `codesign` 能用它签名。p12 用 3DES 和 SHA-1 加密，因为 OpenSSL 3 默认的 AES 在 macOS 12 上不能导入。没有设置 `P12_PASSWORD` 时，脚本生成一个随机密码并打印出来。

然后：

1. 把 `quicklaunch-signing.p12` 和它的密码存进密码管理器，删掉桌面上的文件。
2. 设置 GitHub secrets（脚本最后会打印这几条命令）：

   ```sh
   base64 -i quicklaunch-signing.p12 | gh secret set MACOS_CERTIFICATE
   gh secret set MACOS_CERTIFICATE_PASSWORD
   gh secret set MACOS_SIGNING_IDENTITY --body "Quicklaunch Self-Signed"
   ```

**不要更换证书。** 换了证书，designated requirement 就变了，所有用户的授权都会丢失一次。证书丢失或到期（10 年）时只能换：在 CHANGELOG 里写明，并提醒用户更新后重新授权。改用 Apple 的 Developer ID 也一样。

## 更新密钥

`go tool mygo keygen` 生成 `mygo-update.key`（私钥）和 `mygo-update.pub`（公钥），并打印它们的位置。

- 私钥存进密码管理器，再用 `gh secret set MYGO_UPDATER_PRIVATE_KEY < mygo-update.key` 存入仓库。
- 公钥写进 `mygo.json` 的 `updates.publicKey`，`updates.github` 是 `carloscage2026/quicklaunch`。
- 私钥丢失后，已经安装的应用再也收不到更新；私钥泄露后，任何人都能给用户推送代码。两种情况都只能换一对新密钥，发一个需要用户手动下载安装的版本。

## CI 用到的 secrets

`release.yml` 根据 secrets 是否存在决定做哪些事：

| Secret | 内容 | 没有时 |
|---|---|---|
| `MYGO_UPDATER_PRIVATE_KEY` | 更新密钥的私钥 | 发布失败：没有更新清单的版本，已安装的应用无法更新到它 |
| `MACOS_CERTIFICATE` | `quicklaunch-signing.p12` 的 base64 | macOS 构建用 ad-hoc 签名，用户每次更新后都要重新授权 |
| `MACOS_CERTIFICATE_PASSWORD` | p12 的密码 | 同上 |
| `MACOS_SIGNING_IDENTITY` | 证书的名字，`Quicklaunch Self-Signed` | 同上 |
| `APPLE_ID`、`APPLE_TEAM_ID`、`APPLE_APP_PASSWORD` | 预留：有 Developer ID 之后用于公证 | 不公证 |
| `WINDOWS_CERTIFICATE`、`WINDOWS_CERTIFICATE_PASSWORD` | 预留：Windows 代码签名证书（.pfx 的 base64）和密码 | Windows 构建不签名 |

## 验证授权是否保留

需要在自己的 Mac 上手动做一次。最简单的办法是用 CI 发布的前两个 beta：安装 beta.1，授予完全磁盘访问权限，让它更新到 beta.2，再看设置的搜索页是否仍显示"已获得完全磁盘访问权限"、面板上是否没有横幅。

也可以在本地构建两个版本：

```sh
# 把证书导入登录钥匙串（只需一次；codesign 第一次使用私钥时会询问，点"始终允许"）
security import quicklaunch-signing.p12 -k ~/Library/Keychains/login.keychain-db -T /usr/bin/codesign
go tool mygo build -sign "Quicklaunch Self-Signed" -skip-dmg -o /tmp/ql-v1
# 把 mygo.json 的 version 临时改成 0.1.1（不要提交）
go tool mygo build -sign "Quicklaunch Self-Signed" -skip-dmg -o /tmp/ql-v2
```

1. 把 `/tmp/ql-v1/darwin-*/Quicklaunch.app` 复制到"应用程序"，打开它，在欢迎窗口选"完全磁盘访问"并在系统设置里允许。
2. 退出应用，用 `/tmp/ql-v2` 里的应用替换"应用程序"里的那个，再打开。
3. 授权保留时，设置的搜索页显示已获得权限，面板上没有横幅。
4. 对照：用 `-sign -` 构建两个版本重复一遍，替换后授权丢失，面板上出现横幅。
