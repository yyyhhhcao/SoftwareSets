# 应用图标

MyEnjoy 的软件图标统一使用透明宝箱原图 `resources/icon.png`。

- `mygo.json` 显式指定这张原图；构建工具从它生成 macOS ICNS、DMG 卷图标和 Windows EXE 的所有尺寸图标资源。
- `internal/app/logo.png` 是应用内部的 128×128 图标。
- `internal/app/tray.png` 是菜单栏和系统托盘的 32×32 彩色图标。
- 各平台入口使用平台自己的官方标识，与软件图标分别管理。

更换原图后，在项目根目录运行：

```sh
go run ./cmd/appicons
go test -short . ./internal/...
go tool mygo build -platform darwin/universal,windows/amd64 -skip-notarize -skip-installer -o build.noindex
```

不要分别手工修改小图标，以免大小图标再次不一致。
