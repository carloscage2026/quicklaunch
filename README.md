# Quicklaunch

Quicklaunch 是一个键盘启动器，交互方式参考 Listary：按下全局热键，在任何应用之上唤出搜索面板，输入几个字母就能找到并打开应用、文件和文件夹。它用 [MyGo](https://mygo.run/) 的原生 UI 编写，纯 Go 实现，不用 cgo，也不用 webview。

> 项目处于早期开发阶段，功能还不完整。

## 开发

需要 Go 1.27.3 或更高版本，不需要其他工具链。

```sh
go tool mygo dev     # 构建开发版并在代码变化时自动重启
go test ./...        # 运行测试
go tool mygo build   # 打包当前平台的安装包，输出到 build/
```

参与开发前请先阅读 [AGENTS.md](AGENTS.md)，其中有代码规范、提交规范和发布流程。

## 许可证

[MIT](LICENSE)
