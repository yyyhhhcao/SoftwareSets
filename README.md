# MyEnjoy

简体中文 | [English](README.en.md)

MyEnjoy 是一款桌面软件，在同一个窗口中提供 **抖音、哔哩哔哩、红果、小红书、百度贴吧、知乎** 六个平台。应用启动图标为透明背景的礼物盒。

## 使用截图

红果内容浏览与平台切换菜单：

![MyEnjoy 红果内容网格与平台切换菜单](docs/screenshots/myenjoy-overview.png)

## 功能

| 平台 | 当前能力 |
| --- | --- |
| 抖音 | 浏览、搜索、播放、登录；私信发送文字和图片、粘贴图片、预览图片，以及将视频分享到聊天；内嵌官方创作者中心投稿。 |
| 哔哩哔哩 | 浏览、搜索、播放和登录。 |
| 红果 | 浏览、搜索、播放短剧与漫剧，并保存本地观看进度。 |
| 小红书 | 内嵌浏览、搜索、阅读笔记和登录；平板风格布局，网页跳转在软件内处理。 |
| 百度贴吧 | 内嵌浏览贴吧和帖子、登录；平板风格布局，网页跳转在软件内处理。 |
| 知乎 | 内嵌问答、搜索、专栏和登录；响应式平板布局，链接在应用内打开。 |

点击左上角切换平台。快捷键为 `⌘1`—`⌘6`，Windows 上为 `Ctrl+1`—`Ctrl+6`，顺序与上表一致。可修改第五个平台的 `internal/app/webplatform/config.json`，填写名称、网址和本地图标文件名后重新构建。[查看配置和构建说明](internal/app/webplatform/README.md)。

抖音支持「投稿」入口：点击右上角「投稿」在应用内打开官方创作者中心，按官方页面登录、选择文件、填写文案并确认发布。「返回浏览」会保留当前投稿页面；切换抖音账号或退出应用会关闭页面，未发布内容请先使用官方草稿功能保存。小红书投稿页在应用内打开，macOS 补充 Safari 浏览器标识以改善版本识别兼容性。实际上传和发布尚需登录验证。

登录会话分别保存在本机，重新打开软件时会尝试恢复。会话过期时需要重新登录。

## 运行

macOS 13 或更新版本可下载 [MyEnjoy 1.0.1 通用版 DMG](https://github.com/yyyhhhcao/SoftwareSets/releases/download/v1.0.1/myenjoy-1.0.1.dmg)，同时支持 Apple Silicon 和 Intel。打开 DMG 后将 MyEnjoy.app 拖入“应用程序”。此版本未经过 Apple 公证，首次打开可能需要在系统安全设置中手动允许。

Windows 10/11 64 位可下载 [MyEnjoy 1.0.1 EXE](https://github.com/yyyhhhcao/SoftwareSets/releases/download/v1.0.1/MyEnjoy-1.0.1-windows-x64.exe)，单文件运行。此文件未经代码签名，首次打开可能出现安全提示；Windows 真机启动尚未验证。

需要 Go 1.27.3 或更新版本。在项目根目录执行：

```sh
go run .
```

运行短测试：

```sh
go test -short . ./internal/...
```

构建同时支持 Apple Silicon 与 Intel 的 macOS 通用版 DMG：

```sh
go tool mygo build -platform darwin/universal -skip-notarize -o build.noindex
```

DMG 位于 `build.noindex/darwin-universal/`，内含 MyEnjoy.app。

如需在本机浏览器访问抖音私信，启动时设置 `MYDOUYIN_DM_PORT=8766`，然后打开日志中的私信链接。该页面仅监听 `127.0.0.1`，且需要桌面应用保持运行。

## 本机数据

设置、历史记录和登录会话保存在本机应用数据目录。软件不自动检查、下载或安装更新。升级时手动替换应用包，并保留本机应用数据目录。

许可条款见 [LICENSE](LICENSE)。
