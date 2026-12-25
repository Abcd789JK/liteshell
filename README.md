# LiteShell

自己用的 SSH 客户端，照 FinalShell 的样子做的。
左边监控、右边终端、下面文件和命令，一个窗口看完一台服务器。

Go + MyGo 原生界面，终端用 Ghostty 的 libghostty-vt。
不用装 Java，也没有 WebView。界面全中文。

还在改，最新版本看 Releases。

## 功能

- 左侧监控：CPU、内存、交换、进程、网速、延迟、磁盘，跟随当前标签
- 多标签终端：Ctrl+F 查找，8 套配色，字号字体可调
- SFTP 文件：目录树加文件列表，拖拽上传，内置编辑器（保存走临时文件替换，会断开硬链接、丢 ACL/xattr）
- 文件面板跟随终端 cd，不用改服务器配置
- 快捷命令：分类管理，点一下发到当前标签，默认一条不带
- 传输队列：上传下载并行跑，记录和进度在传输页签，可取消、失败重试、断点续传（.part 临时文件）
- 连接管理：分组、搜索、软删除可恢复，私钥登记后直接选
- 跳板机：选一台已有连接作跳板，终端、文件、监控全走同一链路
- 代理连接：SOCKS5 / HTTP，每条连接单独设置，代理密码存系统凭据管理器
- 端口转发：本地、远程、动态 SOCKS，连接后自动启动，状态在监控列
- 标签条有连接/断开小按钮，点一下断开、再点原标签重连；也可开断线自动重连
- 主机密钥首次确认，变了可确认后更新新指纹并连接
- 在线升级：设置「关于」页检查更新，下载校验后手动替换

监控只支持 Linux 服务器，读的是远程 `/proc`。

## 下载

在 [Releases](https://github.com/Abcd789JK/liteshell/releases) 下。

Windows 两种包：

- 便携版 zip：解压双击 `LiteShell.exe`，和 `ghostty-vt.dll` 放同一目录
- 安装包 setup.exe：默认装到 `%LocalAppData%\Programs\LiteShell`，不要管理员权限，安装时可以改目录

两种包都没签名，第一次打开会弹 SmartScreen，点「更多信息 → 仍要运行」。

macOS 是 universal dmg，Intel 和 Apple 芯片都能跑，需要 macOS 13 或更高。
没签名公证，第一次打开会被拦：右键选「打开」，
或跑 `xattr -dr com.apple.quarantine /Applications/LiteShell.app`。

Linux 是 tar.gz，解压后 `./liteshell` 直接跑，
或跑包里的 `install.sh` 装到 `~/.local`。

## 配置

Windows/Linux 配置和程序放同一目录：`config.json`、`settings.json`、`commands.json` 等，
整个文件夹拷走就能换电脑用，备份也是拷文件夹。
程序目录不可写时退回系统应用数据目录。
macOS 配置在 `~/Library/Application Support/LiteShell`，升级替换 .app 不丢。

密码不在配置文件里，存系统凭据管理器（Windows 凭据管理器、macOS 钥匙串；
Linux 需要 Secret Service，如 gnome-keyring）。
换电脑要重输。私钥只存路径，口令同样进凭据管理器。

## 开发

需要 Go 1.27.3 以上。

```sh
go run .
go test ./...
```

打包用 MyGo 的工具：

```sh
go run github.com/egoist/mygo/cmd/mygo@v1.0.0-beta.14 \
  build -platform windows/amd64 .
```

产物在 `dist/windows-amd64/`。`linux/amd64`、`darwin/universal` 同理，
dmg 要在 macOS 上打。

发版：升 `mygo.json` 的 version，CHANGELOG 写好对应章节，push main。
Actions 自动建 Tag 和 Release，三平台资产带 SHA-256 校验文件。
升版才发，Tag 缺失或 Release 资产不齐会自动补发，资产不齐不转正式发布。

## 参考

界面布局参考 FinalShell 和 Finallyshell，代码是自己写的，
和它们没有关系。终端核心用 Ghostty 的 libghostty-vt，
界面框架用 MyGo。

## 许可

MIT。界面图标来自 Lucide（ISC），不打包字体，全用系统字体。
第三方许可见 [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md)，
每个发布包里都带 `LICENSE` 与它（macOS 在 .app 的 Contents/Resources 里）。
