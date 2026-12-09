# 通用网页平台模板

第五个平台当前配置为百度贴吧，使用官方图标。它和小红书一样使用原生 WebView，保留网站原有的页面和登录流程；仍可通过配置文件更换平台。

## 只需修改这里

编辑同目录的 `config.json`：

```json
{
  "name": "百度贴吧",
  "url": "https://tieba.baidu.com/",
  "icon": "tieba.png"
}
```

| 字段 | 填写内容 |
| --- | --- |
| `name` | 平台名称，显示在菜单和窗口标题中。 |
| `url` | 完整的 HTTP 或 HTTPS 首页地址。留空则显示配置说明。 |
| `icon` | 本目录中 PNG 图片的文件名，例如 `icon.png`。留空则使用应用图标。 |

网址不要放在图片字段中；图标使用本地 PNG 文件，不支持远程图片链接。JSON 字段名、双引号和逗号需保留，末尾不要添加多余逗号。

## 放入图标

将自己的图标保存为 `internal/app/webplatform/icon.png`，然后把 `icon` 改成 `"icon.png"`。推荐使用 256 × 256 的正方形透明 PNG，界面会自动缩放显示。图标和配置会一起编译进应用，无需额外分发文件。

## 构建与查看

修改配置或图标后，需要重新构建并完全退出旧程序，再打开新程序。已经安装的旧程序不会读取源码目录里的新配置。

在项目根目录运行：

```sh
go test -short . ./internal/...

go tool mygo build \
  -platform darwin/universal,windows/amd64 \
  -skip-notarize -skip-installer \
  -o build.noindex/web-platform
```

macOS 通用 DMG 在 `build.noindex/web-platform/darwin-universal/`；Windows EXE 在 `build.noindex/web-platform/windows-amd64/`。生成 DMG 需要在 macOS 上构建；仅构建 Windows 可将 `-platform` 改为 `windows/amd64`。

启动后点击左上角的“百度贴吧”或你配置的名称；快捷键为 macOS `⌘5`、Windows `Ctrl+5`。页面提供返回和刷新操作。可在设置中调整平台显示顺序。

## 会话和适用范围

- 使用本机持久 WebView 会话，切换平台不清除 Cookie；退出再启动时会尝试恢复登录，网站使会话过期时仍需重新登录。
- 切走时将该网页静音，返回时恢复声音；保留页面实例以保留浏览位置。
- 支持具有网页版的平台，不会把手机 App 或本地 EXE 嵌入软件。
- 当前模板提供一个可配置入口；不提供通用的内容抓取、网站接口适配或副屏播放。
- 网站是否允许内嵌访问、登录验证、第三方跳转及视频格式兼容，仍由站点和系统 WebView 决定。更换网址后应实际验证。
- 配置错误或图标缺失会在页面中显示原因。模板不会默认给远程页面开放本地 Go 方法。

重新发布安装包时，请在根目录 `mygo.json` 更新版本号；不要覆盖已经发布的同版本安装包。
