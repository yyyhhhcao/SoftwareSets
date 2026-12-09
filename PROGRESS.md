# PROGRESS

## MyLive 交互整理与虎牙原生扫码的已知局限（2026-12-08）

- **做了什么**：顶栏只留布局与全局静音，右侧按 `topRightX` 让出主题/置顶/账号/设置，窄窗口布局按钮只留图标；「弹幕」「互动」「分屏」移出顶栏（分屏本在品牌菜单）。每格底栏改成与 B 站直播同款渐变条、鼠标静止 2.5 秒自动隐藏：左侧播放、弹、弹幕设置，右侧线路、适应/铺满、小窗、网页全屏、互动（最右下角，三态：开到本格 / 切到本格 / 收起）。格子画面双击放大（单屏时网页全屏）、滚轮调本格音量、右键菜单；多宫格焦点格描边，「与 #1 主画面互换」不重新缓冲；所有布局都能开本格音量滑块；`1x2/2x1` 不再丢线路按钮。MyLive 接入小窗（滚轮/↑↓ 在有直播的格子间切换）。快捷键 H/Y/J/Space 走通用 `playerKeys`，X 互动、Enter 互动并聚焦输入框、B 本格弹幕、P 小窗、Shift+=/- 调本格音量。账号入口按焦点格平台直达并在登录成功后自动关窗，锁定画质可点去扫码，B 站只读互动栏有「去登录」。左栏点主播优先填空闲格；订阅/分组删除改为二次确认；「返回订阅」与 Esc 清空搜索词。虎牙扫码改为 Go 直接调 `udblgn.huya.com` 的 `getQrId → getQrImg → tryQrLogin`，不再从隐藏 WebView 截二维码。
- **验证到哪一步**：全仓 `go test -short . ./internal/...` 与 `go vet` 通过（`TestBiliPhase3DynamicMineSpacePGCAndLive` 全量跑时偶发超时一次，单跑 5/5 通过，与本次改动无关）；虎牙接口用真请求拿到 qrId、300×300 PNG 和 `stage 0`，httptest 覆盖「等待 → 确认带 Cookie」「拒绝即过期」。`macbox` 真窗口走查：1x1/2x2 底栏、窄格收起、互动右下角打开、右键菜单、小窗打开/回到主窗口、窄窗口顶栏不重叠、虎牙弹窗直接出码。
- **已知局限**：
  - 虎牙扫码确认后的 `stage` 值（按前端 SDK 约定取 2）与 Cookie 下发方式（`Set-Cookie` 或 `domainUrlList`）**没有真扫过**；每次状态变化会写一行 `huya qr: stage N, M cookies` 日志，扫一次即可核对。确认后没拿到 `yyuid/udb_*` 时提示改用网页密码登录或粘贴 Cookie。
  - 斗鱼仍走隐藏 WebView 截二维码，没改；若斗鱼也出不来码，可照虎牙改成原生接口。
  - 网页全屏下格子标题栏兼作拖窗区，右上角互动栏展开时 Windows 标题栏三键可能压在互动栏头部，没在 Windows 真机看过。
  - 「与主画面互换」只在格子标题栏按钮和右键菜单，没做拖拽标题栏互换。

## Android TV 番茄小说（MyFanqie）的已知局限（2026-12-08，#374）

- **做法**：内核新增第九个 TV 模式 `fanqie`（`internal/core/mode_fanqie.go`），直接用桌面的 `internal/fq`，数据放在 `Douyin/fanqie`（和桌面同样的目录结构，但在电视本机）。频道依次是推荐、书架、最近在读、排行；搜索走 `fq.Service.Search`。书的详情页把目录当成唯一一条线路的选集；加入书架走 `Interact` 的 collect。另加两个接口：`GET /api/v1/fanqie/chapter`（不带 item 时从上次读到的那一章、那一段开始）和 `POST /api/v1/fanqie/progress`。进度写进 `fanqie-shelf.json`，同时按桌面 `fqRecordHubProgress` 的格式写进 hub，所以「继续观看 · 七端同步」里会出现这本书；桌面自定义书源的条目（`src:` 开头）在 TV 历史里滤掉。电视端新加 `RemoteState.Reader` 和 `ui/ReaderScreen.kt`：→ ↓ 频道下、OK 单击翻到下一页，← ↑ 频道上翻到上一页；翻过章末进下一章（下一章已预取），翻过章首回到上一章的最后一页；长按 OK 或按菜单键打开字号、上一章/下一章、目录、退出的面板；字号存在电视本机。触屏上点左三分之一往前翻、点右三分之一往后翻、点中间打开面板。
- **验证到哪一步**：Go 端假站点测试覆盖「读第一章 → 记到第二章第 3 段 → 重新打开从那一段开始、从目录点进去从章首开始、最近在读与继续观看都显示读到第 2 章」；契约夹具加了 `readChapter`、`readProgress`，Kotlin 端解码通过；状态机测试覆盖翻页、长按 OK 开面板、返回键退出。Android TV 12 模拟器（1080p）连真实番茄接口实测：推荐、排行有封面；《国医圣手》662 章目录分组正常；阅读器翻页、调字号、章末自动进下一章、往回翻落到上一章最后一页、退出后详情页显示「继续阅读 第2章」、重启 App 后进度和书架都还在；内核直连真实接口搜「十日终焉」返回 9 本，读第一本第 1 章（共 1496 章）拿到 66 段正文。电视界面上的搜索（九宫格输入）没点过。
- **已知局限**：
  - 阅读进度只存在电视本机，不和电脑的书架、进度同步（客厅伴侣没有同步 `fanqie` 目录），也没接番茄云书架。
  - 付费、锁定章节只显示「需要在番茄小说 App 里购买或登录后才能读」，电视上没有番茄登录。用了番茄私有字体、而内置字表又对不上的章节，会提示「有些字显示不出来」，没有像桌面那样下载字体来渲染。
  - 按屏幕高度减一行来翻页，页底最后一行可能只露出半截（下一页会从它开始）；没有按行精确分页。
  - 没在真实电视和触屏平板上走过，也没测过付费书、自定义书源（TV 上只显示内置番茄源的书）。
  - 详情页的目录一次把全部章节传给电视，几千章的书 JSON 会到几百 KB，没在低端盒子上量过打开速度。

## 第四波桌面播放底层与小窗/下载/隐身体验的已知局限（2026-12-08，#310 #372 #313 #363 #366 #371 #370）

- **Windows 本机回环流 `IStream` Range 读取（#310，mygo `5e105276`）**：`v0.2.96` 提报者日志确认 Windows 11 26300 上系统 Media Foundation 网络源对本机回环 HTTP 流不给 `MFMEDIASOURCE_CAN_SEEK`（`source flags 0x4, seekable none`）。现改为对回环、总长已知且支持 Range 的非清单流由 Go 直接发 Range 请求封装 `IStream` + `MFCreateMFByteStreamOnStream` 喂给引擎（含断流续读与释放即取消请求），HLS/DASH/直播流维持原网络源。MSI（Win11 22621）全量 `ui/video` 测试矩阵通过，**仍需提报者在 Windows 11 26300 真机复测（HLS 与 Source Reader 路径未改）**。
- **Windows 窗口不可见时后台推进解码帧（#372、#313，mygo `5d176e48`）**：MF 帧服务模式仅在 `OnVideoStreamTick` 时放帧，此前只在窗口重绘 `Frame()` 中调用；MSI 实测窗口隐藏 15s 后恢复，带音轨视频前 4s 掉至 6–9fps（`#313`），音画拆轨的无声视频流（抖音/红果）画面与进度彻底冻在隐藏时刻（`#372`）。现改为播放中且 200ms 无窗口取帧时后台每 100ms 调一次 `OnVideoStreamTick`（不拷贝纹理，暂停/关闭即停），MSI 实测恢复后立即 30fps 且进度与真实时间一致。
- **macOS 抖音内嵌页后台预热初始鼠标移动（#363，`9f3ec37`）**：吸收贡献者补丁思路，在 macOS 的 `web.page()` 确认安全 SDK 就绪后对尚未见过真实 `isTrusted` `mousemove` 的文档派发一次居中 `mousemove` 并等待 300ms（在 `warm()` 阶段提前消化耗时；用户已移动过真实光标的验证面板绝不补发）。`goja` 行为单测通过，**待真实抖音登录环境复测免闪窗效果**。
- **自定义下载位置（#366，`722504f`）、小窗滚轮/快捷键与横竖屏固定（#371，`fb32464`）、隐身模式（#370，`bb578c9`、`4af2f4b`）**：「设置 → 通用 → 下载位置」与下载列表支持更改目录/恢复默认并在 WebDAV 备份 `keepLocal` 中隔离本机路径；小窗补齐透明滚轮接收层、常用播放/切集快捷键与「自动 / 竖屏 / 横屏」方向锁定；新增会话级「隐身模式」（抖音/TikTok/红果/B站/小窗控制栏眼睛按钮 + 全局快捷键），鼠标移出窗口 150ms（6px 边缘容差）后全透明 + 鼠标穿透 + 去阴影，移回即恢复。无头 UI 测试与单测全绿，**尚未在双平台多 DPI 真窗口下做人工走查**。

## 第三波桌面跨平台修复与窗口体验的已知局限（2026-12-08，#363 #300 #329 #350 #362 #345 #310 #347）

- **macOS 视频宿主层遮挡网页鼠标移动（#363、#300，`3821ced`）**：播放视频后 `internal/media/layer_darwin.go` 的全窗宿主 `NSView` 即使隐藏画面仍响应 `hitTest:`，导致 WebKit `WKMouseTrackingObserver` 丢弃全部 `mousemove` / `pointermove`，仅放行点击，触发抖音验证码 `[5014][502]`。现改用 `MyDouyinVideoHostView`（`hitTest:` 返回 `0`），未采用 JS 合成事件。`macbox` 实测播视频后弹验证面板 `isTrusted` `mousemove/pointermove` 从 `0/0` 恢复为 `20/20`，原生控件遮挡区不穿透。**尚未在真实字节验证码上复测**；后台隐藏透明签名页本就收不到真实鼠标移动，不在本次修复范围内。
- **Windows 标题栏三键圆角背板与清屏自动隐藏（#329、#350，mygo `92140d46`、`21c74fb5`，MyDouyin `22d3740`）**：三键悬停/按下背板改为 36×28 DIP 圆角矩形（圆角 6 DIP，关闭键保留系统红色）；`Window.SetWindowButtonsAutoHide(true)` 在清屏且当前帧显示了播放器（抖音/TikTok、红果、B 站点播与直播、人人、TV）时把三键绘制为 `alpha 1` 透明像素，鼠标移入右上角立即显形。纯函数像素单测与 `TestClearScreenHidesWindowButtonsOverPlayers` 通过，**尚未在 Windows 真机核验深浅色/高 DPI 观感与 Snap Layout 悬停菜单**。
- **最小化缩到托盘与托盘继续播放（#362，`76c0be5`）**：外观与窗口新增「最小化窗口时缩到托盘」（`minimizeToTray`）和「缩到托盘时继续播放」（`trayPlaying`）；进入托盘后「切走窗口时」自动让路，复用后台跟进计时器维持循环与连播。`macbox` 实测 `⌘M` 收进托盘继续播放并正常还原，**尚未在 Windows 真机复测托盘长时循环音频**。
- **Wayland 长按 `→` 不进 2 倍速（#345，mygo `ea071092`）**：mygo Linux 画布此前拿到键盘焦点就调用 `gtk_im_context_focus_in`，Wayland `im-wayland` 启用 `zwp_text_input_v3` 后 Fcitx 5 把长按重复键拆成「松开 + 按下」，`ShortcutRepeated()` 恒为 `false`。现改为仅在「有键盘焦点 + 聚焦文本输入框 + 未禁输入法」时给输入法焦点。WSL Ubuntu 单测通过，**尚未在真实 Wayland + Fcitx 5 桌面实测**。
- **Windows Media Foundation 忽略跳转与位置卡死（#310，mygo `a220c48b`）**：MSI（Windows 11 22621）上用无 Range 的流复现了 `SetCurrentTime` 返回 `S_OK` 却不跳转、不发 `SEEKED`、`Position()` 永远卡在目标秒数的同款症状。现改为在「有新画面且引擎未处于 seeking」或 `SetCurrentTime` 失败时释放卡住的目标时间，并记录 `HRESULT`、实际位置、`ready/network state`、`seekable` 范围与 `source flags`。**提报者 Windows 11 26300 上各平台源为何不可跳仍待升级后日志确认**。
- **红果长暂停后续播头两秒无声诊断（#347，`560565e`）**：代码侧无法区分「mygo 空闲 5 秒关闭 WASAPI 输出后声卡唤醒吞字」与「暂停期预读挤出拆轨 2 MB 音频块导致重连 CDN」。拆轨暂停 10 秒以上续播 2 秒后记录一行 `split: resumed after … the picture moved … and the sound …, the sound sought N times`，待提报者复现日志定位。

## MyBili 一批体验改进的已知局限（2026-12-08，#351 #359 #360 #361 #349）

- **做了什么**：F5 刷新当前列表（#351）；分享一点即复制链接，右键复制 BV 号（#359）；普通视频按本机时间线续播到上次的分 P 和秒数（#360）；画面右键单击/双击可映射到开关评论区、返回上一页、回到首页（#361）；#349 里的首页封面常驻、弹幕滑块、同色括号计数、弹幕占上方黑边、X 开关侧栏与拖拽侧栏宽度。
- **验证到哪一步**：每项都有行为单测（多数在旧代码上先红后绿），全仓 `go test -short . ./internal/...`、`go vet`、Windows amd64 交叉编译通过；弹幕设置面板、两种合并样式、600 px 侧栏在 headless 渲染里看过。没在真窗口、真 B 站账号下点过，深色/英文界面也没逐项看。
- **已知局限**：
  - #360 只读本机时间线（hub），不读登录后 `/x/player/wbi/v2` 的 `last_play_time`：在手机或网页上看到一半，回到这里不会接上。本次之前记下的多 P 视频记录没有分 P（`Ref` 为 0），会在第 1 P 的那个秒数续播，看过一次后就对了。10 秒内、离结尾 5 秒内不续播。
  - #361 设了双击动作时，单击要等 500 ms（取系统默认双击时间）才执行；系统双击时间调得更长的人，两次点击间隔在 500 ms 以上时会先执行单击再执行双击。只接了点播画面，直播间画面没接。
  - #349 同色括号只换计数的样式，不像 pakku 那样按重复次数放大字号；默认仍是彩色角标。占上方黑边只对 B 站、人人和分屏副栏生效，下方黑边始终留空。侧栏宽度只有点播页能拖，直播间侧栏仍随窗口。首页封面缓存加到 200 张 / 80 MB（GPU 纹理为主），没在低显存机器上量过。
  - #349 第 5 项「分 P 下载 / 全部下载」没做：`internal/media` 的 DASH 计划已有纯 Go 的音视频合流（`buildDASHMuxedInit`、`muxDASHSegmentToFMP4`），可以照 `DownloadSABR` 写一个 `DownloadDASH`，任务接进 `dyDownloadJob` 的下载列表（像红果的 `platformHongguo`）；但它是一整个功能（每任务重新取流、地址约 2 小时过期、Referer、画质随登录、分 P 批量、断点续传），要用真实 B 站 CDN 验证，留作单独一批。

## 番茄小说（MyFanqie）功能全量补齐的已知局限（2026-12-08，#323 #353 #354 #355）

- **做法与合入范围**：
  - **免登录直读与口径收尾（#323，`2a5d67a`、`da50847`、`c4a4ea7`）**：`Service.Chapter` 与 `Service.Directory` 默认优先走匿名 App 通道，自动失效旧 `fanqie-web` 目录快照，失败或付费章节回退网页通道；付费章节/短篇/出版物仍保持锁定。同步更新应用内文案、英文 `i18n`、角标（`番茄正文`/`试读` vs `网页正文`/`网页试读`）、`ROADMAP.md` 与 `#323` 评论，修复 `saveProfileLocked` 建目录顺序与 `app_reader.go` `errors.Is`。
  - **基础增强（`2635eba`）**：修复分屏副栏阅读器抢占主栏快捷键（未放大时不注册窗口快捷键）；#353 安全子集接入 SSRF 防护 URL 书源导入（复用 `publicClient` DNS+dial 校验、禁 HTTPS 降级、限重定向与 4 MiB 上限，继续显式拒绝 Legado JS 书源）；WebDAV 备份可选同步 `mydouyin-fanqie-shelf.json` 与 `mydouyin-fanqie-sources.json`（合并恢复、404 向后兼容、不被动触发 `ensureFQ` 与钥匙串）；`appClient` 补齐只读 `BookDetail` 与 `Search` 回退（MIT `openfanqie` 端点）。
  - **听书 TTS MVP（#355，`7e33934`）**：新增 `internal/fq/tts` 与 `internal/app/fq_tts.go`，支持系统离线语音（macOS `/usr/bin/say` WAV、Windows 零 CGO 隐藏 PowerShell SAPI WAV）与 OpenAI 兼容 `/v1/audio/speech`（WAV/MP3，API Key 仅存系统钥匙串，配置页明示第三方音色提示）、失败自动降级系统语音、独立 LRU 磁盘音频缓存（默认 200 MiB，WebDAV `keepLocal` 隔离本机 `cacheDir`）、段落高亮与自动滚动/翻页、下一段预合成、自动切章、`mygo/audio` 0.5x–2.0x 保调变速与 `mygo.NowPlaying`。引入纯 Go `go-mp3`（Apache-2.0），未引入 LGPL `mygo/audio/aac`。
  - **云端书架同步（#354，`4e7de21`）**：经 `ego-browser` 实测 `fanqienovel.com` 已登录网页书架读写接口（`bookshelf/info/v:version/`、`api/bookshelf/multidetail`、`api/book/simple/info`、`bookshelf/add/v:version`、`bookshelf/delete/v:version`），clean-room 实现 `internal/fq/cloud_shelf.go` 与 `internal/app/fq_shelf_sync.go`。严格只同步内置 `fanqie` 源（自定义书源与全部书签完全隔离），保留本地阅读进度与历史，乐观增删失败回滚，顶栏显示「同步」与「上次同步：HH:MM」，报错显式提示不静默吞错。顺手修复 `auth.go` `/api/reader/user/info` 漏解析 `data.id`。
  - **整书节流缓存、TXT 导出与阅读快捷键（`30dbde1`）**：新增 `internal/fq/batch.go` 与 `internal/app/fq_batch.go`（默认 `1.0s + 0~600ms` 抖动、每 20 章休 6s、可随时取消、连错 5 次熔断、跳过锁定与已缓存章节、原子 `.part` 导出 UTF-8 TXT）；在 `shortcuts.go` 新增 `scopeFanqie` 与 8 项可自定义阅读快捷键（默认 `[`、`]`、`PageUp`、`PageDown`、`G`、`B`、`R`、`Cmd+F`），并修复副栏放大时 `playerKeys`/`playPause` 抢键及关闭查找栏后焦点残留。
  - **文档（`9a02581`）**：新增透明底 `docs/fanqie-icon.png`，更新 `README.md` 与 `README.en.md` 至八模式。
- **已知局限与未验证项**：
  - **#355 官方听书音色**：`ego-browser` 核查确认 `fanqienovel.com` 网页端无官方听书/TTS 接口（`BookShelf.js` 直接显示「浏览器暂不支持听书」）；官方服务端音色待后续协议抓包或 Sidecar 扩展。Linux 系统离线 TTS 返回 `ErrUnavailable`（可改配 OpenAI 兼容服务）。
  - **#354 云书架实测缺口**：`ego-browser` 禁用 CDP `Network.getCookies`，未能枚举 HttpOnly Cookie，需用 Go 侧仅带 `allowedFanqieCookies` 的真实登录态复测一次；实测 `multidetail` 与 `simple/info` 均省略 `author`，新同步书籍在打开详情/目录前不显示作者；云端阅读进度（`/api/reader/book/progress`）与分组/置顶字段未纳入本次范围（测试账号为空书架/空进度）。若官网后续启用 `x-secsdk-csrf-token`，需补 `HEAD /ttwid/check/` 握手（`csrf_session_id` 已入白名单）。
  - **出版物付费判定**：`app_reader.go` 仍保守将 `sale_type == "publication"` 判为 `paidPublication = true`；网页探测发现 `三体I`（`7475670062314032152`）在 `bookPayInfo["0"]` 为 VIP 而在 `bookPayInfo["1967"]` 免费。
  - **目录回退缓存**：`app_catalog.go` 失败回退写入 `fanqie-web` 快照后，`Service.Directory` 下次仍跳过 24h TTL 重试 App 通道。
  - **未做项**：`#353` Legado（阅读）JS 书源不计划内置；EPUB 导出、`docs/index.html` 官网页、MyFanqie 实机截图、`FQ_LIVE_TEST=1` 本轮复跑与 Android 平板端未做。

## Windows 长时间连播内存与线程增长的已知局限（2026-12-08，#342）

- **查到什么**：MSI（Windows 11 22621，Intel Arc + RTX 4070 Laptop）桌面会话实测，原先 `mygo/ui/video` 每打开一集视频都新建一套独立的 `ID3D11Device`、`ID3D11DeviceContext` 与 `IMFDXGIDeviceManager`。`IMFMediaEngine::Shutdown()` 与 `Release()` 同步返回那一刻，Media Foundation 后台异步队列仍持有 `mgr=7, ctx=3, dev=27` 个 COM 引用，而 `e.notify` 用假引用计数（恒返回 1）当场调 `CoTaskMemFree`，压测重用该内存块时触发崩溃。对照实验确认：仅残留 1 个 `ID3D11Device` 引用就会钉死 `+17.2` 个驱动工作线程、`+40.0 MiB` 私有内存、`+110` 个句柄；残留整套引擎与设备为 `+18.2~25` 线程、`+65~90 MiB` 私有内存、`+180` 句柄，按红果每分钟切 1 集算，120 分钟正好对应报告的 `2934 线程 / 22167 句柄 / 12.4 GB`。
- **改了什么**：① `mygo/ui/video/mf_windows.go` 改为全进程共享单个视频 `ID3D11Device` 与 `IMFDXGIDeviceManager`（仅在 `GetDeviceRemovedReason != 0` 时退役重建），关闭引擎释放环形纹理后冲洗上下文；② `e.notify` 改为真实原子 COM 引用计数，等 Media Foundation 最后一个异步引用 `Release` 归零再 `CoTaskMemFree`；③ `mygo/internal/gpu/d3d11` 给共享视频纹理与 NV12 纹理补齐弱引用，窗口最小化空闲 `TrimIdleImages` 与周期 `sweep` 在源表面被 GC 回收后立即释放共享纹理；④ `MyDouyin`「复制诊断信息」新增 `进程资源` 行（Windows 私有内存、线程、句柄，以及各平台 Go 堆、协程、播放器活跃/累计打开数）。
- **验证到哪一步**：MSI 桌面会话实跑 `mygo` 的 `ui/video` 与 `internal/gpu/d3d11` 单测全过（除原本即失败的 `TestOpenDataContainers`）；`MyDouyin` 接入新 `mygo` 后，双路 1080P CENC 视频（HEVC + H.264）同帧分屏并发硬解正常出画（总线程 47），连续 30 集 `1080×1920` HEVC CENC 预热 + MP4 拆轨 + 响度均衡切集后收尾 `PM=204.6 MiB`、`Threads=46`、`LiveCounts 活跃 0 / 累计 33`。
- **没覆盖的**：MSI 是 Windows 11 22621，没有报告者的 Windows 11 Pro for Workstations Dev（`10.0.29716`）环境，未在 `29716` 上实跑 2 小时红果自动连播。若 `29716` 的 `mfmediaengine.dll` 自身还有独立于 D3D11 设备的后台线程泄漏，升级后复跑 20 分钟点一次「复制诊断信息」即可从 `进程资源` 行直接确认。

## Windows 红果拖进度条无效（#310）、切回前台画面卡（#313）没复现（2026-12-07）

- **测了什么**：MSI（Windows 11 22621，Intel Arc + RTX 4070 Laptop）上：① 窗口里用 Media Engine 播 ffmpeg 造的 CENC 加密 MP4、真实红果一集（1080P hvc1，本机放和直连红果 CDN 两种），走 #223 的 MP4 拆轨，拖到 20 s / 40%、+5 s、−10 s、2 倍速，0.1 s 内落到目标，`split sound to` 跟着走；② 编出本仓库的真 App（单独的 APPDATA，复制 Mac 上的红果设备与会话），打开真实剧集，走 `hgSeek` 和 V/方向键同一条 `seekBy`，开着 AI 字幕自动启用，都正常；③ 同进程开一个更大的窗口盖住播放窗口并抢走焦点 10 s，再切回，帧率约 58/s 不掉、画面位置一直走。
- **差在哪**：两位报告者都是 Windows 11 26300（26H2），MSI 是 22621；#258 也是 26300，报告者说开系统代理时 MF 连本地回环地址都受代理支配。#310 的报告者同时配了 AI 字幕（#314）。这几项在 MSI 上都没法照搬，没有找到代码里的根因，没改播放逻辑。
- **加了什么**：Media Engine 把一次拖动吞掉（1.5 s 后画面还在原处）时，app.log 记一行 `player: a seek to … had not landed after 1.5 s: the picture at …, MP4 split / segment split / the sound with the picture`。等数据时 MF 会直接报目标位置，这种情况不记（那是转圈，不是「没反应」）。正常拖动和卡数据的拖动在 MSI 上都核对过不会误记；真正被吞的拖动在 MSI 上造不出来，这一行没有实际触发过。
- **要报告者给的**：升级后复现一次，贴「复制诊断信息」里的这一行；再试关掉系统代理是否就好；和 v0.2.89（#223 拆轨之前）对比一下进度条。

## 红果短剧下载的已知局限（2026-12-07，#315）

- **做法**：红果的集作为「下载列表」里的第三种任务（`platformHongguo`，`internal/app/hg_download.go`），和抖音/TikTok 共用取消、重试、在文件夹中显示、清除记录和 `douyin-downloads.json`。每次下载都重新 `ResolvePlayback`（地址会过期），经 `media.ExposeProxy` 拿到和外部播放同一份解密后的流（加密单文件 MP4 解密并做 HEVC Level 修正；DASH 合成分片 MP4），写 `.part`，收全后改名；失败或取消删 `.part`。只有账号本来能播的集拿得到地址，没有绕过任何付费或鉴权。
- **入口**：播放栏「下载这一集」图标（排在最后，栏窄时最先让位）、红果播放页的 V 键、选集抽屉「下载全部」（逐集排队，显示「下载中 X/N · 取消」，跳过已在「下载」里的集）、红果侧栏「下载列表」。文件在 `下载/<剧名>/第001集.mp4`，剧名去掉 Windows/macOS 不允许的字符、结尾的点和空格、设备名，最长 80 字。
- **验证到哪一步**：单测覆盖文件名、跳过已下载、取消不留文件、短包不落盘，以及用 ffmpeg 造的 CENC 加密 MP4 经真实代理下载后画面、声音解码 md5 和明文一致（Mac 和 MSI Windows 都跑过）。真实红果一集（1080P，hvc1+AAC，7.3 MB）在 Mac 上经 `hgSaveEpisode` 下载，解码 md5 和 `ffmpeg -decryption_key` 解原文件一致。界面只在 headless 渲染里看过浅色主题，没在真窗口里点过，也没看深色主题。
- **没做的**：没有断点续传，中断后从头下；清晰度用当时播放的那档，重启后从列表重试按「智能」；同名的两部剧会进同一个文件夹，集号相同的会被当成已下载跳过；DASH（独立音轨）路径没用真实红果流下载过（抽样里没遇到 DASH）。

## Windows Source Reader 打开回环地址的已知局限（2026-12-07，#314）

- **改了什么**：MyDouyin 自己用 Source Reader 打开本地代理地址的地方（AI 实时字幕取音频、红果/抖音 MP4 拆轨的声音、DASH 拆轨的 `audio.ts`）以前走 `MFCreateSourceReaderFromURL`，按浏览器代理设置联网；mygo 的 Media Engine 从 `eeb28452` 起对回环地址不走代理，这几处没有。现在回环地址经 `IMFSourceResolver::CreateObjectFromURL` 打开，属性里放一个 `MFNET_PROXYSETTING_NONE` 的代理定位器工厂（`internal/media/mf_loopback_windows.go`）。AI 字幕打不开音频时不再一律报「无法解码此音轨」，只有 MF 读到了却不支持的格式才这么说，连不上报「无法读取当前视频的音频…」，HRESULT 记进 app.log。
- **验证到哪一步**：MSI（Windows 11 22621）上新路径确实调用了工厂；字幕相关测试、Source Reader 测试全过；红果真实一集在窗口里拆轨播放、拖动、±5/10 秒都正常。新单测在原代码上红（连不上被报成「无法解码此音轨」）、新代码上绿。**22621 本来就不对 127.x 走代理**，连手动指定一个不存在的代理都照样能读，所以「系统代理导致 Source Reader 读不到」在这台机器上复现不了，是按 #258 和 MS 文档（HTTP 默认用浏览器代理）推断的。#258 的报告者在 26300 上说 mygo 的同类修复对 Media Engine 没生效，这次的修复在 26300 上管不管用也没验证，要等 #314 报告者升级后看 app.log 里的 `AI subtitles:` 行。

## macOS MyBili 2.5× / 3× 的已知局限（2026-12-07，#284）

- **根因**：macOS 上 B 站 DASH 原本经代理转成 HLS（fMP4 分轨，无 I 帧列表）交给 AVPlayer。AVPlayer 对这种 HLS 的 `canPlayFastForward` 为 false，倍速超过 2× 就停（rate 回 0），`poll` 的「停了就重启」每次只往前推一点，画面约每秒 1 张。ffmpeg 自己切的普通 HLS 同样如此，和代理无关。实测：同一片子渐进 MP4、单个分片 MP4 文件在 3× 都是每秒约 90 张不同画面。
- **改法**：DASH 点播在 macOS 改由 `AVMutableComposition` 拼两条轨，代理把每条轨整个当文件给（`video.mp4` / `audio.mp4`，就是原来的 `serveM4S`，加密轨照旧边读边解）；文件里的 hev1/dvhe 改名成 hvc1/dvh1，否则 AVFoundation 当文件播不出画面（HLS 时接受 hev1）。拼不起来（拿不到轨道）时退回原来的 HLS。
- **验证到哪一步**：本机（Apple Silicon，macOS 27.2）用 ffmpeg 造的 H.264、HEVC hvc1、HEVC hev1、AV1、E-AC-3、FLAC、10 分钟长片，3× 都是每秒约 90 张不同画面、时钟 3.00×；原生 AVPlayerLayer 路径（不取像素）rate=3、时钟 3.00×。真实 B 站访客 DASH（480P，只给到 avc1）3 个视频：修复前 3× 每秒 0–1.3 张、有一个直接 20 秒无画面；修复后 75–90 张。没用登录账号的 1080P/4K/HDR、杜比视界和真 HEVC/AV1 线上流测过；没在 App 界面里点着看，也没听声音是否跟画面对齐。
- **同样的限制还在**：YouTube（SABR 转 HLS）、人人、MyTV 等走 AVPlayer HLS 的点播，在 macOS 选 2.5× / 3× 应该也会这样（推断：普通 HLS 对照组同样失败），这次没改。它们不是整文件，要另想办法。
- **合成要做的**：开播时用已弃用但仍可用的同步 `tracksWithMediaType:` 读轨道。响度均衡沿用 HLS 时的做法（不挂 tap）。
- **合成的代价（2026-12-07，#303）**：上面「本机 7–80 ms」只对短片成立。AVFoundation 拿分片 MP4 当文件时会把整条轨从头读到尾才交出轨道（文件末尾补 `mfra` 也一样，只有非分片 MP4 只读文件头）。#303 那条 31 分钟 480P 视频：合成 9 s、起播前下 114 MB；HLS 0.3–0.5 s、0.6 MB；登录后的 1080P/4K 只会更久，原先 12 s 一档的超时还会逐档降清晰度。所以 0.2.90、0.2.91 的 MyBili 长视频在 macOS 起播很慢。现在默认仍走 HLS，只在 B 站倍速高于 2× 时用合成：打开时已高于 2× 就直接合成（每档等 90 s），播放中调到高于 2× 就在原位重开一次，画面上显示「正在准备 2 倍以上倍速…」，要等整条轨下完。常用 2.5× / 3× 的人每个视频仍会等这么久，要根治得让代理自己读出各分片的 moof 拼成普通 MP4 的 moov（未做）。

## 4K 超分与插帧的已知局限（2026-12-05，#185）

- **做的是交给外部播放器**：红果播放栏的「外部播放」把这一集经本机代理解密后交给 mpv / PotPlayer / IINA / VLC，从内置播放器停下的地方接着播（`internal/app/ext_player.go`）。设置 → 红果短剧里选播放器、填启动参数，mpv 有三个预设：RTX 超分（`--vf=d3d11vpp=scale=2:scaling-mode=nvidia`，只有 Windows）、Anime4K 着色器、SVP 插帧（`--input-ipc-server`）。Windows 上 SVP 自带的 mpv（`SVP 4\mpv64\mpv.exe`）会单独列出来。
- **内置播放器做不了的原因**：Windows 上 mygo 的 `ui/video/mf_windows.go` 用 IMFMediaEngine 帧服务模式，每帧用 `TransferVideoFrame` 按片源原尺寸（`GetNativeVideoSize`）转成 BGRA 共享纹理，再由 mygo 的渲染器缩放。整条管线没有 ID3D11VideoProcessor，RTX VSR 要在 `VideoProcessorBlt` 之前对处理器调 `VideoProcessorSetStreamExtension`（NVIDIA 的私有 GUID），只能在 mygo 里新建一个视频处理器替掉这一步，改的是 mygo 模块，不在本仓库。macOS 上 AVPlayerLayer 自己画帧，要做 MetalFX 超分得改用 AVPlayerItemVideoOutput 取帧再送 Metal，也是重写渲染。插帧要拿连续的解码帧做光流并改输出帧率，两边的系统播放器都不交出帧，纯 Go 里也没有能实时跑的光流实现。
- **验证到哪一步**：参数位置和预设有单测；加密流用 ffmpeg 造了 CENC 加密 MP4，经 `media.ExposeProxy` 解密后用 `BuildExternalPlayerArgs` 起 ffprobe 逐帧解，60/60 帧、无报错（直接读加密文件有 9 行解码错误）。没用真红果流走过，没在 RTX 显卡、装了 SVP 或 Anime4K 的机器上看过画面；MSI（RTX 4070）可以去测 RTX 超分预设。
- **范围**：只接了红果。MyTV 本来就有外部播放；B站和 YouTube 是音视频分轨（YouTube 还是 SABR），人人、抖音没接。启动参数对 macOS 的 .app（IINA、VLC.app）不生效，它们走 `open -a`。
- **播放栏变挤**：红果播放栏多了「外部播放」和「分屏」两个图标，按宽度预算排在小窗前后；1100 宽的窗口开着选集时，清晰度那一格会先让出来。

## 分屏的已知局限（2026-12-05，#166）

- **两栏是两个模式**：每个模式只有一份状态（`a.hg`、`a.bili`…），副栏就是把一个模式留着不挂起，只画它的播放器和一条控制栏（`internal/app/split.go`）。所以同一个模式开不了两路（两个红果、两个抖音号都不行），也只有两格，没做 3/4 格和「场景」保存。
- **抖音、TikTok 只能放主栏**：短视频共用 `a.pages`、`a.paused` 和直播间 WebView，有 24 处 `isShortVideo()` 按 `a.mode` 判断。副栏只放红果、B站（点播和直播）、YouTube、人人、影视。主栏是抖音时点「交换主副栏」，抖音会停掉，副栏变空，在主栏选好后点「固定到分屏」放回去，抖音再从原处打开。
- **副栏只有播放器**：播放暂停、上一集下一集、静音、时间。没有弹幕、进度条拖动、清晰度和倍速；要这些就交换到主栏。快捷键仍只管主栏。副栏不封顶 1080P，两路 4K 硬解没在弱显卡上试过。
- **音量一份，静音两份**：音量大小两栏共用；主栏的静音就是原来的静音按钮（`a.muted`），副栏的在副栏标题栏，交换时静音跟着内容走。
- **主栏变窄时**：各模式按 `a.roomSize` 排版（窗口宽乘主栏比例），侧边抽屉在换栏后按新宽度重新决定开不开。主栏窄于约 600 时，抖音顶栏的搜索框会压住左边的品牌字。只用 headless Tester 和假播放器验证了布局、静音、换集、交换和关闭后释放；没在真窗口里同时放过两路 AVPlayer / Media Foundation，Windows 只做了交叉编译和 vet。

## 抖音多账号的已知局限（2026-12-05，#167）

- **每个账号一个 WebView Session**：账号列表存在 `Douyin/accounts.json`，各账号的 cookie 和 localStorage（含 ticket guard 签名密钥）放在各自的 mygo Session 里（`internal/app/dy_accounts.go`）。升级前的那个登录还在默认 Session，资料载入后自动记成第一个账号，不用搬数据。`Douyin/cookies.json` 和 `guard.json` 只镜像当前账号，伴侣同步和 TV 端读到的也是当前账号。
- **macOS 13 及更早**：mygo 的命名 Session 在这些系统上只存在内存里，App 退出后新加的账号会丢登录，切过去会弹扫码。默认 Session 里的老账号不受影响。只在 macOS 27 上跑过单测和渲染，没在 macOS 13 上实测。
- **没在真账号上切换过**：切换、添加、移除的界面和状态清理用单测和 headless 渲染验证，没用两个真抖音账号扫码切换过，也没验证切换后点赞、评论这类经页面写入的请求不会让会话失效。Windows 只做了交叉编译和 vet。
- **切换时丢掉没上报的观看记录**：和退出登录一样，切换时上一个账号还没上报给抖音的观看记录直接丢弃，不会算到下一个账号头上。

## AI 实时字幕的已知局限（2026-12-04，#132）

- 直播通过首批分段与当时的播放器时钟对齐，之后按分段序号接续。字幕延迟包含分段、转写和翻译时间。用本地 FLV 和 MPEG-TS 直播流验证了出音频，尚未在真实直播间测量字幕与画面的偏差。
- PCM 能量门限会跳过静音和低能量底噪，服务返回高 `no_speech_prob` 的段也会被丢弃。有声背景音乐和人声仍可能同时触发转写。只返回纯文本的接口按整块音频显示字幕。
- macOS 通过 HTTP 读取普通 MP4 音频时要求源站支持字节范围。Linux 需要系统 GStreamer 和对应的音频解码插件。
- Windows Media Foundation 已通过零 CGO 交叉编译。MSI 的 SSH 连接超时，尚未实机验证。Linux GStreamer 的原生解码与定位在 arm64 Linux 来宾系统验证，amd64 完成了零 CGO 交叉编译。

## YouTube 固定画质、默认剧场、前贴片倒计时与后台更新的已知局限（2026-12-04，#128 #129 #130 #131）

- **前贴片没法真跳过（#129）**：广告本来就没播，SABR 每次请求都把广告槽报成「拒绝」（`internal/media/sabr.go` 的 `adSkips`）。剩下的等待是 YouTube 服务器给的 backoff，时长约为广告长度的 0.8 倍（[yt-dlp #14646](https://github.com/yt-dlp/yt-dlp/issues/14646)、[iter.ca](https://iter.ca/post/yt-adblock/)），等待期间服务器不给任何正片分段，所以也没法在等的时候预取正片。网上流传的 `contentPlaybackContext.isInlinePlaybackNoAd: true` 已经失效：2026-12-04 用 WEB 客户端对 dQw4w9WgXcQ 请求 `/youtubei/v1/player`，带不带这个参数都返回 `SLOT_TRIGGER_EVENT_BEFORE_CONTENT` 的前贴片槽；另外 4 条视频直接要求人机验证，没测到。这次只做了倒计时和进度条，没在 App 里用真带广告的视频看过倒计时。
- **重启后只回到长视频（#131）**：B 站、YouTube、红果、人人、影视的播放页会按 hub 时间线记的位置重新打开；抖音、TikTok 的推荐流和各家直播间只回到原来的模式。参数往返（`--resume=<源>:<ID>`）用假播放器测过，没用正式签名的更新包走过一次真重启。
- **装好后不马上重启时**：mygo 的 `Install` 不影响正在运行的 App。macOS 是退出后由辅助进程换包；Windows 是运行中就把文件换掉，旧进程继续跑。Windows 上换完文件后长时间继续播放有没有问题，没实测。
- **双击切剧场会先闪一下暂停（#130）**：第一下单击照常暂停，第二下恢复播放再切剧场，和 YouTube 网页一样。测试里的 Tester 只发单击，双击没在真窗口里点过。
- **固定 2K、4K 要有 AV1 硬解**：没有 AV1 硬解的电脑选不到 2K、4K，固定成 4K 时按 1080P 播，画质菜单里会写「本片没有 4K，已回退到 1080P」。

## R2 连不上时回退 GitHub 的已知局限（2026-12-04，#87）

- **只在连接出错时回退**：更新检查、更新下载、引擎清单和引擎安装包连 `dl.imclawd.tech` 出错（如运营商 reset）时，改从 GitHub Release 的 `latest/download/<同名文件>` 再取一次（`internal/netproxy/mirror.go`）。R2 返回 4xx/5xx 不回退；连接被吞、一直没响应时，mygo 30 秒的响应头超时可能先到，也不回退。本机用造出来的 reset 验证过：清单和 12 MB 安装包都从 GitHub 取到，大小与清单一致。报告者那边的运营商没实测，GitHub 在他那边能不能直连不知道。
- **取的是 GitHub 最新 Release**：R2 先发、GitHub 后发的那几分钟里，两边版本可能对不上，这时回退会 404，下次检查再取。
- **引擎回退要求 xiugou-tv 有 Release**：`publish-tvbox-engine.sh` 从 1.3.3 起同时在 `margbug01/xiugou-tv` 建 Release；1.3.2 及更早只在 R2 上。红果播放配置 `hg-playback.json` 不回退，取不到用内置默认值。

## 红果搜索与抖音互动（2026-12-03，#73 #72）

- 红果综合搜索首屏的条数由上游决定。本机搜「重生」，请求 20 条和 40 条的首屏都返回 5 条。桌面端会在首屏显示后提前取一页，当前搜索页会保留各分类的结果和滚动位置。
- 抖音的三个写入动作已按网页版表单接线，界面和请求格式用测试替身验证。尚未在独立测试账号上提交不感兴趣、推荐与取消推荐。

## YouTube 的 HDR 回退（2026-12-03）

- macOS 原生播放器以 `-11868` 拒绝当前显示输出的视频轨时，YouTube SABR 播放会保留进度和暂停状态，复用当前视频会话并尝试一次 SDR。源端没有兼容 SDR 时，播放器显示错误。本机用单轨 PQ 和 SDR 的本地 HLS 验证了原生错误和出画，YouTube 上触发闪退的原视频未端到端复测。

## 图文实况与推荐流的已知局限（2026-12-03，#69）

- **实况被截短的原因是停留时间从图片出现算起**：实况图停留 max(3.5 s, 实况长度)，却是从图片出现开始计时，实况要下载、出第一帧才开始播，打开慢多少就被截掉多少（假播放器复现：3 s 的实况打开要 2 s，只播了约 1.5 s）。现在停留时间从实况第一帧算起，打开中的实况最多等到 10 s（`maxLiveDwell`），打不开就当原图翻过去。真播放器打开要多久没量到：这台 Mac 上软件解码 80～150 ms 出第一帧，原生 AVPlayer 没有窗口出不了画面，没法在测试里量；报告者那边（看录屏是 Windows）多慢不知道。没做预加载下一张实况（网页版会提前建好后几张的 `<video>`）。
- **实况本身就只有两三秒**：接口给的 `duration` 和文件实际时长一致（实测 2.167 s 对 2.166667 s，65 帧 30fps）；同一条帖子另一张 2.9 s，抖音网页版另几张 2.1 s、1.73 s。图片字段里没有「循环播放」之类的标志（看过 `clip_type`、`live_photo_type`、`video` 全部字段）。左上角「实况」标签可以点：从头再播一遍，暂停时也能播，播完回到原图；自动播放时会等重播播完再翻下一张。自动播放仍只播一遍（#59）。重播是重新打开这段实况，没用跳转；只用假播放器测过逻辑，没在真窗口里点过。
- **`TestLivePhotoPausesWithSlideshow` 本来就偶尔失败**：约 1/10（#69 之前的代码 30 次失败 3 次），失败时暂停后假播放器的 `Playing()` 还是 true；`toggle` 会同步调 `syncClip` 暂停实况，像是测试用的 `ui.VideoPlayer` 暂停不是立即生效，没深查。
- **推荐流刷不到图文是抖音服务器给的**：`tab/feed` 把 `video_type_select` 换成 0、2、去掉，登录状态各取 6 页，48 条全是 `aweme_type 0`；「精选」57 条也全是视频。抖音网页版自己的推荐页（ego lite，未登录）刷了 22 条，也全是视频，参数和我们一样。图文只能从作者主页、搜索、关注、历史里看到。没在登录的网页版上核对过。

## 抖音私信、通知看视频的已知局限（2026-12-03，#68）

- **认得的分享只有三种**：视频（消息类型 8）、图文（77）、评论（105），三种 content 都带 `itemId`，在会话里照抖音网页版画成卡片：视频、图文是竖封面加作者，图文右上角有叠图标；评论是「分享 @某人 的评论」加内容，下面是「来自视频」的小封面和标题。三种都是在网页里转发给自己的真消息，实测点开后作品 ID 对得上，视频有播放地址，图文有 7 张图。直播间、名片、商品等其他分享仍显示「[分享或卡片，请在抖音里查看]」，没见过它们的格式。
- **作者和评论所在作品的标题要多读一次**：私信 content 里没有作者名（没有 `content_name`），评论分享也没有作品标题，所以打开会话时按 `itemId` 逐个调 `Video()` 读一遍（从最新的读起，读好的会缓存，再点卡片当场打开，不等请求）。读到之前卡片上只有封面，没有作者和标题；某条读失败就一直缺这些，点了退回原来的边读边打开。请求一条接一条发，分享多的会话就读多少次，没限量；靠后的卡片要等前面的读完才有作者。
- **私信只有每个会话最近几条**：仍然只读收件箱首次同步带的消息，更早的要 `get_by_conversation`（cmd 301），没做。会话列表最多翻 10 页；用每页 5 个强制翻页实测过，17 个会话全拿到、没有重复，默认每页多少个没量过。
- **通知只有点赞、评论、回复带「查看视频」**：用的是通知顶层的 `aweme_id`，关注通知没有视频。

## YouTube 4K 的已知局限（2026-12-03）

- **4K 只走 AV1，VP9 的 4K 播不了**：YouTube 的 H.264 最高 1080p，4K 只有 AV1 和 VP9。实测 macOS 27.2（M6）的 AVPlayer 打开 MP4 封装的 4K VP9，进度在走，但 3.5 秒里一帧都没解出来（同样的 4K H.264 解出 102 帧），VideoToolbox 也报 VP9 不能硬解。所以只给了 AV1 版 4K 的视频才有 4K 选项，只有 VP9 版的仍最高 1080p。
- **Windows 的 AV1 走合轨 fMP4，只在 2K、4K 用**：检测到装了 AV1 视频扩展、显卡有 AV1 解码能力（`SABRSupportsAV1`）才列出 2K、4K；选了才走 AV1，「自动」和 1080p 及以下仍是原来的 H.264 + MPEG-TS。MSI（RTX 4070 + Intel Arc）在桌面会话里实测：本地造的 12 秒 4K AV1 + AAC 经合轨 fMP4 HLS，约 1 秒出画，3840×2160，1 倍速走，拖到 8 秒从 8.46 秒接着播，截图有画面。没在 Windows 上用真 YouTube 视频播过（这次 YouTube 一直要求验证）；没有 AV1 硬解的 Windows 电脑看不到 2K、4K。
- **真 YouTube 视频的 AV1 格式没核对过**：发版前格式列表拿不到（要求验证），用的是 SVT-AV1 本地编码的素材，没确认 YouTube 的 AV1 init 和分段跟它一样能被合轨。
- **Windows 上两个 SABR 测试原本就失败**：`TestSABRProxyFMP4AndSeek`、`TestSABRPlaysBeforeTheOpeningAnswerEnds` 测的是 macOS 的分轨 fMP4，Windows 走 TS 拿不到 `video_seg_*.m4s`，主干上同样失败，不是这次改出来的。

## YouTube 下载的已知局限（2026-12-03，#58）

- **没用真 YouTube 下载过，速度不知道**：发版前实测时，这台机器上的正式版和测试版点开 YouTube 视频都被要求「确认不是机器人」，没起播，所以没量到下载一个 10 分钟视频要多久。SABR 是给边看边拉设计的，服务器会不会按播放进度限速、10 分钟视频要不要下 10 分钟，都还没确认。复测：完成登录验证后，`DY_YT_CHECK=aqz-KE-bpKQ DY_YT_SAVE=1` 跑同包标识的测试版，日志里 `youtube: saved` 那行有耗时。
- **验证过的只有文件本身**：用 ffmpeg 造的 H.264/AAC 分轨分片素材，走假 SABR 服务器下载。900 帧视频一帧不少、能完整解码；macOS AVPlayer 和 Windows MediaPlayer（MSI）都能读出时长、播放、拖到第 20 秒。Windows 拖动的快慢没测准：SSH 会话里拖一次要 7～34 秒，普通 MP4 也一样，没在桌面会话里测。
- **按正在播的清晰度下载**：1080p 及以下存 H.264（哪里都能放）；2K、4K 存 AV1，只有 YouTube 给了 AV1 版、这台电脑又能硬解 AV1 时才有。直播、会员和受 DRM 保护的视频不支持，点了会提示。
- **下载是分片 MP4**（每个视频分段一个 moof+mdat），没改写成 moov 在前的普通 MP4。VLC、Windows「电影和电视」旧版是否都认，没测。
- **下载中途退出 App 会留下 `.part` 文件**在「下载」文件夹里；下载期间关掉播放页不影响下载。
- **一个视频一次下载**：点了以后按钮变成「下载中…」，另一路 SABR 会话和播放同时拉流，带宽两边分。

## MyTikTok 写入与直播列表的已知局限（2026-12-03，#42）

- **本机没有 TikTok 账号，写入没实测**：图片帖、图片帖配乐、收藏换成 `/api/item/collect/`（取消是 `action=2`）这几项，都是报告者 @aiwenhan2012-star 在 macOS 上用真账号实测过的补丁；这边只用测试服务器核对了发出去的参数。
- **关注仍关不上**：`/api/follow/` 的参数已经和网页版一致，服务器仍回 `follow_status 1` 加 `request ghosted`，实际没关注上。报告者补过 secsdk 的 csrf token，也确认 X-Bogus、X-Gnarly、msToken 都带了，还是一样。同一个账号在 Chrome 和官方 Mac App 上关注都正常，推测 TikTok 把隐藏的 WebView 当成了机器人。现在会如实提示失败。连续被 ghosted 十几次后，同一个 WebView 的收藏也会开始无声失败。
- **点赞是账号风控**：同一个账号在 Chrome 和官方 Mac App 上也点不了，红心 3 秒后会被撤回，所以 App 这边没改。
- **直播列表要借直播页签名**（报告者补丁）：`webcast/feed/` 只有在 `/live` 页面上发，安全 SDK 才会签上 X-Gnarly、X-Dynosaur。所以每拉一次列表，隐藏 WebView 都要先切到 `/live`，连拉 3 页，再切回原页面。这一趟要好几秒，期间其他 TikTok 接口会排队等 WebView 回来（`pageMu`）。本机没有账号，真实列表没实测，是报告者用真账号在 macOS 上测的。
- **打开直播间时 `/api/live/detail/` 总回 400**（`status 10201 missing required fields`）：失败后会用列表里的地址播放，不影响观看，但每次打开都多一次白跑的请求。缺哪个字段没查到，要有账号对照网页版才能定位。
- **电视端只有 FLV 的 TikTok 直播间**：`playLive` 会在所有 HLS 地址之后再试 FLV，经代理转成 HLS。单测用本地 FLV 样本跑通了，还没在真电视上播过 TikTok 直播。
- **TikTok 图片帖的签名地址过期后不会刷新**：`refreshAlbum` 只会拿抖音的 ID 重新读，所以在 TikTok 模式下不跑。很久以前载入的图片帖如果图片打不开，要刷新一下列表。
- **TikTok 模式没有「观看历史」「稍后再看」**：「我的」里这两个标签、底栏的「稍后再看」按钮和 L 键都已隐藏或失效，看过的视频也不再报给抖音。只会记进本地的跨模式历史。

## TikTok 作者作品被拒的已知局限（2026-12-03，#60 #51）

- **App 这边拿不回来，只改了提示**：Mac（WKWebView）和 MSI（WebView2）上用全新的匿名身份，作者作品接口一开始都正常（23 个）。同一个身份连跑几轮之后，`/api/post/item_list/` 开始返回 200 但内容为空，加 `from_page=user`、`coverFormat` 等网页版参数也一样。此时推荐和评论照常能加载，TikTok **自己的**作者主页也只显示资料、没有作品，视频页、探索页、搜索页、作者主页上都没有出现滑块。等了 5 分钟、删掉 `ttwid` 后都没有恢复。所以没加「弹出验证」：试过，但验证页上没东西可点，等 3 分钟才会关掉。
- **什么时候恢复、换代理节点或登录有没有用，都没测出来**：提示里只写了「稍后再试」。

## 标题栏按钮、实况图、下载的已知局限（2026-12-03，#57 #59）

- **标题栏按钮只在 MSI 上反向复现过**：报告者的条件是 App 深色、系统浅色，按钮被画成黑色。MSI 系统是深色，没去改主人的系统设置，复现用的是反过来的条件（App 浅色、系统深色）：修复前按钮是白色，修复后是黑色，属于同一个机制。
- **实况视频本身只有 720p**：抖音网页接口给的实况视频只有一档 `normal_720_0`（H.264，720x960 或 1280x720，0.47～2.0 Mbps；看了观看历史里的 7 条，2026-12-03），静态图则是原图（最大 2160x2880）。所以视频播放的那 1.5～3 秒画面一定比原图软，而且视频和原图的取景不一样，开始和结束都会跳一下。现在的做法是只播一遍，播完回到原图，不再循环。
- **实况视频打开慢时，可能在播完前被切走**：每张图停留 `max(3.5 秒, 视频时长)`，从图片出现开始算，但视频从打开到出第一帧在 MSI 上要 0.4～0.6 秒。所以接近 3 秒的视频（比如 2.967 秒那条）最后一小段可能被下一张切掉。这次没改停留时长。
- **下载进度只在测试里看过**：`TestSaveVideoShowsProgress` 在 macOS 上和 MSI 上（交叉编译的测试程序）都通过了，没有在运行中的 App 里真的下一个视频看提示。
- **「下载」挪过位置的情况没实测**：MSI 上 `KnownFolderPath(FOLDERID_Downloads)` 读到的和注册表 `User Shell Folders` 里的设置一致，但 MSI 的「下载」没挪过，没在真正挪到别的盘的机器上试。也没加自选下载路径的设置项：报告者要的就是跟着挪过的「下载」走。

## Win11 抖音长按右箭头的切速停顿（2026-12-03，#33 #26）

- 长按 `→` 时，`playerKeys` 在首次键盘重复时切到 2×，松开时恢复原倍速，两次都直接调用 `applyRate`。短按仍前进 5 秒。#26 的 120 毫秒合并只用于加速、减速和重置快捷键，合并连续按键后仍须调用一次 `SetRate`。
- MSI 的 Win11 22621.3880 桌面会话里，用 `OpenVideoWithOptions` 经回环代理播放 540×960、30 fps 的 H.264 MP4。测试在 1× → 2× → 1× 时使用 App 的 `Live.SetSpeed`，并采样 Media Foundation 交给 D3D11 的新帧。各组交替跑五次，确认了实际速率和播放进度。素材为合成视频，带 AAC 和去掉 AAC 的版本使用同一份视频码流。测量覆盖播放层，未驱动 App 键盘或报告者的原始视频。

| 条件 | 进入 2× 的最长帧间隔（毫秒，中位数〔范围〕） | 恢复 1× 的最长帧间隔（毫秒，中位数〔范围〕） |
| --- | ---: | ---: |
| AAC，有声 | 170〔146–185〕 | 121〔109–157〕 |
| AAC，静音 | 135〔129–153〕 | 109〔104–136〕 |
| AAC，只调 `SetPlaybackRate` | 173〔148–183〕 | 139〔106–157〕 |
| 移除音轨 | 31〔27–31〕 | 36〔36–37〕 |

- 各组切速前的最长帧间隔约 36 毫秒。只调 `SetPlaybackRate` 时，调用在 0.1 毫秒内返回，仍要等后续帧。`IsPaused` 在两次调用返回时都为假。现有证据把停顿定位到 MF 播放含音轨 MP4 时的切速过程。微软的 API 文档只承诺设置播放速率，未保证无缝切换。[IMFMediaEngine::SetPlaybackRate](https://learn.microsoft.com/en-us/windows/win32/api/mfmediaengine/nf-mfmediaengine-imfmediaengine-setplaybackrate)

### 抖音 MP4 拆轨后的对照结果

- 抖音普通点播在 Windows 上启用独立音轨。只处理 `moov` 在预读头内、恰有一条视频和一条 AAC 音轨的渐进式 MP4。其他视频沿用原播放器。
- 独立音轨由 mygo/audio 保调变速。Media Foundation 引擎没有保调选项，倍速时音调跟着升（#78）。原先只拆不超过 16 MiB 的文件，压缩块缓存是 8 格的数组，从不淘汰。现在缓存改为最多保留 8 块（16 MiB），按最近读取淘汰，大文件也能拆轨。往回跳到已淘汰的块时重新下载。MSI 上一个 23 MB、60 秒的 H.264/AAC 文件已确认拆轨，声音播放器开了保调，速度为 2.000。SSH 下没有窗口取帧，MF 画面时钟不走，所以还没测到实际出声的音高。B 站、YouTube 和 MyTV 的直链 MP4 仍由 Media Foundation 合轨播放，倍速会变调；红果见下方 #223。
- 环回代理给 MF 的 MP4 把音轨 `trak` 改成等长 `free`。独立音频解码器读同一路由的原始头，两边共用按需读取的 2 MiB 压缩数据块。MSI 上两个读取方若只共享原先的 256 KiB 预读头，9,314,865 字节的素材会产生 18,367,586 字节的上游响应。共用压缩块时是 9,347,633 字节、6 个请求，原播放器是 9,314,865 字节、1 个请求。多出的 32 KiB 来自取消预读请求时已经发出的数据。
- MSI 交互桌面用合成 540×960、30 fps H.264/AAC 素材交替跑五组。每个模拟 CDN 请求先等 30 毫秒，响应限速 8 MiB/s。从请求到首帧的中位数为 376 → 402 毫秒。切到 2× 后的最长帧间隔中位数为 79 → 34 毫秒，恢复 1× 时为 78 → 36 毫秒。
- 两次切速、跳转和循环后都测到 WASAPI 有输出。正常播放及两次切速时，两路时钟的最大偏差为 88 毫秒，跳到 14.237 秒并稳定后为 11–13 毫秒。四次寻址解码出首个样本的时间戳领先目标 8–19 毫秒。尚未用报告者的片源、App 按键或音画标记实测。
- 启动时返回 Range 503 后恢复了 MF 原音轨。通过预加载打开的视频在约 3.1 秒处注入解码错误，也从该位置恢复原音轨。恢复过程在该次测试中出现 411 毫秒帧间隔。
- #110（2026-12-04）：抖音推荐抽样 14 条视频，旧版 256 KiB 预读让其中 8 条因 `moov` 不完整而跳过拆轨。用同批视频的 MP4 文件头重放 CDN 的 Range 响应，回环代理按需预读最多 2 MiB，14 条都生成了视频与音频两路。`moov` 在文件末尾或超出预读上限时仍用 Media Foundation 合轨播放。MSI 离线，本次只验证了拆轨响应和 Windows amd64 测试二进制的交叉编译，尚未复测按键切速时的实际音频输出。

## Windows MyTV 调速不卡的已知局限（2026-12-03，#26）

- **只拆了 HLS 的 TS 片源**：MyTV 点播的 HLS 若是普通 MPEG-TS 分片、音轨是 AAC 或 MPEG 音频，画面交给 MF（代理把音轨剥掉），声音走 `audio.ts` 由 mygo/audio 保调变速播放。直链 MP4、网盘文件、MKV、fMP4 分片、AES 加密、声音在单独 rendition 里的 HLS 都没拆，交给 MF 带声音播，调速仍会停 170–410ms。抖音普通点播另见上方 #33 的 MP4 拆轨实测。
- **拆分时只给 MF 留码率最高的那一路**：MF 在没有音轨时切码率，时钟会往回跳一个分片长（bipbop 实测回跳约 10 秒，带声音时不会），所以主列表只留一个 variant，不再自适应码率。
- **拖进度后声音最多晚约 1 秒出来**：往回拖或跳出 15 秒外要重开 `audio.ts`，先要拉到那一段（经 Tailscale 转发的非凡片源实测约 0.9 秒），拉到之前只有画面；往前追不超过 15 秒的直接丢帧，不重开。
- **对口型用的是分片里画面和声音首个 PTS 之差**（`segmentPTS`），没有用画面闪光加提示音实测过音画同步，只测了两路的播放位置差（±60ms 以内）。
- **实测都是在 MSI 桌面会话里用探针跑的 `OpenVideoWithOptions` + 每帧 `Sync`**，和 App 的调用一样，但没有在 Windows App 界面里点着 MyTV 播过。非凡资源的 CDN 在 MSI 上 403，经 Mac 转发后测的。
- **Windows 上 `TestSABRPlaysBeforeTheOpeningAnswerEnds`、`TestSABRProxyFMP4AndSeek` 原本就失败**（改动前的 HEAD 在 MSI 上同样失败），与这次无关。

## Windows 红果倍速保调的已知局限（2026-12-06，#223）

- **红果 DASH（独立音轨，主力路径）已拆**：MF 播 `video-only.m3u8`（只有画面的 fMP4），声音走 `audio.ts?from=i`（音轨解密后按 sidx 子段封成只含 AAC 的 MPEG-TS），由和 MyTV 同一个 `splitDecoder` 解码、mygo/audio 保调变速。原合轨 `stream.m3u8` 不变：开播时画面或首帧声音任一打不开就直接播合轨；播放中声音解码失败、输出设备出错或画面报错，`restoreNative` 从当前位置换回合轨，只试一次。
- **未加密的红果单文件 MP4** 打开了 `SplitMP4Audio`，复用抖音的 MP4 拆轨：只有 URL 扩展名是 `.mp4`、`moov` 在前、一条视频一条 AAC 的才会拆，其余照旧合轨。真实红果单文件的 URL 形态没核对过。
- **加密单文件 CENC MP4 也拆了（2026-12-07，v0.2.88 后的复测）**：上面「主力是 DASH」的判断是错的。2026-12-07 用 App 自己的 `ResolvePlayback` 抽了 23 部剧、46 集（每部第 1 集和中间一集），全部是加密单文件 MP4（`cenc-aes-ctr`，没有 `dynamic_audio_list`），没有一集走到 DASH，所以 v0.2.88 上所有剧倍速仍然变调。抽 8 部看解密后的结构，全都是 `moov` 在前的渐进式 MP4（不是 fMP4），一条 hvc1 视频加一条 AAC-LC 立体声，单段 elst，现有 MP4 拆轨能直接接受。现在 CENC 路由的 `mp4Split` 从 `cencPlan.serve` 读解密后的字节（`cencPlan.openRange`），文件头在 `newCENCPlan` 已缓存的前缀里，不多发请求；HEVC Level 降级和 `stream.mp4` 走的是同一段代码。真实 3 集在 Mac 上核对过：代理给的 `audio-source.mp4` 解出的 PCM 和 `ffmpeg -decryption_key` 解原文件的 md5 一致，`video-only.mp4` 只剩 hevc 一条流、逐帧 md5 一致。分片的 CENC fMP4 和 Source Reader 兜底仍不走这条拆轨（后者本来就是 mygo/audio 保调）。**没在 Windows 上听过**，复跑步骤同下。
- **音画对齐靠时间线推算，没在 Windows 实测**：`audio.ts` 的起点按音轨 sidx 的最早呈现时间减去 elst 偏移算（和合轨时两条轨用的时间线相同），假定 MF 报出的画面位置就是这条时间线。MSI 本次离线（SSH 超时），没在 Windows 上听过声音、测过音画差，也没测切速停顿。只验证了代理输出（单测）、Windows amd64/arm64 测试程序交叉编译和 `go vet`。
- **复跑步骤**：MSI 上设 `MYDOUYIN_VIDEO_DIAG=1` 打开红果任意一集，日志不应出现 `DASH split video open` / `DASH split audio`；切 2× 听音调，拖进度、暂停、静音、调音量、切集各试一次；让输出设备出错（比如拔掉正在用的 USB 耳机，未验证这样能触发 `audio.Err`）时，应出现 `split sound failed, restoring native playback` 并继续出声。

## 抖音分享给朋友、红果分类「全部」的已知局限（2026-12-03，#53 #55）

- **分享名单只取一页，最多 50 人**：`ShareFriends` 调 `im/spotlight/relation` 时用 `count=50`，没翻页。实测账号只返回 13 人、`has_more` 为 0，所以多于 50 人时接口怎么翻页、抖音面板会不会列更多，都没验证过。
- **分享名单里的群聊没在真群上试过**（2026-12-04，#134）：顺序照网页版来，最近分享过的人和群、`sorted_info` 里的人和群、互关、单向关注、其他；群名和群头像用 IM 的 `get_info_list`（命令 610）按会话短 ID 查，退出的、被封的（`a:s_banned`）、群类型 1021 的不列。测试账号没有群，610 只在单聊会话上实测过（只给短 ID 和类型就能查到），群这一类型的返回和 `ShareTo` 在面板里按群名找行都没在真数据上跑过；`sorted_info` 也一直为空。私信里的群聊（群名、群头像、每条消息的发送人 `sec_sender`）同样只按 IM SDK 的 protobuf 定义写了，没见过真群的数据。
- **没有真的发出过一条分享**：新的找人代码是在 ego 浏览器的真实抖音页面上跑的，把最后的「点分享」换成了「返回找到的那一行」（改过名的靠头像 1 秒找到，第 13 个靠滚动 2 秒找到，不存在的人报「面板里没有」）。点下去之后读发送结果的那段没改，也没再跑。App 后台隐藏网页里面板会不会自己收起没测过；收起了会重新悬停打开。
- **按头像认人，前提是对方没同时换头像**：面板里的名字是抖音网页的旧缓存（头像是不是也会旧没确认），改名的同时又换了头像的人可能还是找不到，这时提示「抖音的分享面板里没有某某」。
- **红果「全部…」那一项是 App 自己补的**：服务器的分类行里没有「不选」这一项，所以第一项不是值为空时，就在最前面补一个，名字用这一行的名字（「全部主题」）；行名不是「全部」开头的，补上「全部」二字。选了它就不带这一行的条件，实测接口照常返回。

## 红果 Windows「HEVC 扩展已装好还是解不了」的已知局限（2026-12-04，#52）

- 报告者在 Windows 10 + AMD RX 5700 XT 上对照同一个已修正 HEVC Level 的文件，Media Engine 返回 `0xc00d36b4`，Source Reader 能正常出画。MSI 的 RTX 4070 两条路径都能打开同一红果样本，本次改动仍需在报告者的 AMD 机器上确认。
- 红果点播遇到 `0xc00d5212` 或 `0xc00d36b4` 会先用 Source Reader 重试同一清晰度。回退支持 MP4 和双轨 DASH，要先把当集写成临时 MP4，下载上限为 45 秒和 512 MiB，关闭播放器会清理文件。设备仍需有能解码片源的 Media Foundation 解码器。
- 0.2.80 上 RX 6750 GRE 的回退打开了临时文件，但一直不出帧，进程 CPU 为 0。根因没有找到：MSI（RTX 4070 + Intel Arc）上用同一条 App 流程和真实加密样片（含单声道 44.1k 音轨、续播 seek）都正常出画，手头没有 AMD 卡。已知的结构差别只有一个：报告能出画的 RX 5700 XT 补丁是一开始就走 Source Reader，0.2.80 则先让 Media Engine 失败再回退。所以 Source Reader 播起来过一次后，设置里记 `hgSourceReader`，之后（包括重启后）直接用 Source Reader，不再先试 Media Engine，也不用 Media Engine 预热；Source Reader 打不开而 Media Engine 能播时清掉这条记录。只在 Source Reader 真播起来后才记，没装 HEVC 扩展时两者都失败，一键安装、一键修复的引导照常出现。
- 回退各步（拒绝原因、写入字节与耗时、文件尺寸与时长、首帧耗时、失败原因）写进 app.log；Source Reader 单次读取超过 5 秒会记一行，读完再记一次总耗时，用来定位「零 CPU 卡住」卡在首帧、seek 后还是播放中。这些行在 AMD 机器上的结果还没拿到。

## 红果「刷剧」与老板键的已知局限（2026-12-03，#47 #48）

- **老板键没在真键盘上按到过**：测的时候 Mac 锁着屏（`loginwindow` 占着安全输入），CGEvent 和 osascript 发出的 Ctrl+Option+B 到不了任何 App。验证过的部分：在真窗口里录制、保存，`mygo.GlobalShortcut.Register` 返回成功；在真窗口里直接调回调，藏起、回来、再藏起都对（自动化读到的窗口 `visible` 依次是 false、true、false）。系统热键怎么投递是 mygo 现成的 Carbon（macOS）和 `RegisterHotKey`（Windows）做的。Windows 没有实机跑。暂停后再接着播没实测（测试版没登录也没在放视频），用的是「关闭窗口时缩到托盘」那条暂停的路，播放器的切换函数也是同一个。
- **「快捷键改不了」的原因是推断的**：报告者没说用什么系统、按了哪个键。旧版把带 ⌘ 的组合（Windows 上是 Ctrl）一律当成窗口快捷键拒掉，现在只拒窗口自己用的和系统、编辑用的那些（`windowKeys`、`systemKeys`）。macOS 上不带修饰键的录制，在真窗口里本来就是好的（改成 Q 后能保存）。
- **刷剧的剧都来自「发现」的三个频道**（推荐、真人剧、漫剧），一页页往下翻，不是红果 App 自己的推荐流。没看过的优先，没看过的用完了再挑看过的；「发现」翻到底、全都刷过之后，会从头再轮。
- **老板键藏起窗口后，托盘图标还在**：除了再按一次老板键，这是唯一能把窗口叫回来的地方。

## 抖音直播改走 FLV 短分段的已知局限（2026-12-03，#41）

- **Windows 上低帧率的房间仍然起播慢、落后多**：256×256、15 fps 的 HEVC 房间，MF 起播 5.9～8.0 秒，落后桥的最新一帧 7.8～8.1 秒（30 fps 的房间是 1.8～3.5 秒和 3.4～4.6 秒）。MF 起播前攒的缓冲像是按帧数或字节算，不是按秒（推断）；同一房间在 macOS 上起播 0.9～1.8 秒、落后 2.1 秒。
- **Windows 上 HEVC 房间的抖音 HLS 不出画**：MF 播不了 HEVC 的 MPEG-TS，30 秒里一帧都没有；FLV 这条路（fMP4 的 hvc1）能播。所以 HEVC 房间的 FLV 失败、兜底到 HLS 时，Windows 上仍然没画面，和改之前一样。
- **音频是 MP3 的直播 FLV 还走老路**：每段 2 秒整 GOP 的 MPEG-TS，延迟没改善；第一个关键帧后 1 秒视频里没出现音频的流按无声处理，之后来的音频丢掉。
- **只发了 GOP 缓存就断、之后连不上的流**：重连拿到的都是已发过的帧，被去重丢掉，要等 5 次重连失败（约 15 秒）、播放列表加上 ENDLIST 才把那一点点播完。真实断流才会这样。
- **窗口 12 段是余量，不是量出来的必需**：窗口 8 和 12 在 6 个房间各 30 秒里卡顿和起播都一样；选 12 是因为 MF 的播放位置落后最新一段 3.4～4.6 秒，8 段（3.2 秒）已经不包含它正在播的那段。
- **没和网页版直接比**：网页版同样拉 FLV，本方案在 FLV 的 CDN 边缘之后，macOS 再晚 1.7～2.1 秒、Windows 3.4～4.6 秒（推断网页版 flv.js 的缓冲在 1 秒上下，没量）。落后时间用播放位置算：macOS 的 AVPlayer 从首个播放列表的第一段起算（实测位置从 0 开始），Windows 按同样理解，和原型用烧录帧号量出的 3.66～4.63 秒一致。和同一房间的抖音 HLS 比是逐帧对画面量的：macOS 上 HLS 晚 2.0～13.8 秒，Windows 上 H.264 房间晚 0.5～19.5 秒（有的房间 HLS 分段短，差得少）。
- **Windows 的最终数字来自和最终代码相同的那版**：最后一轮复测时 MSI 掉线了（ssh、ping 都不通），用的是 Windows 代码已定稿后的那轮（之后只改了 macOS 的常量和注释）；那轮的落后时间在起播于 0 时刻的房间少算了 0.40～0.46 秒，上面已按此修正。Windows 是在 SSH 会话里跑的，没在桌面会话里跑。

## 抖音直播比网页版晚几秒：Plan A 与 Plan B 原型的测量结论（2026-12-03，#41）

- **只调起播位置和缓冲参数（Plan A）在 macOS 上没有效果，所以没改播放代码**：AVPlayer（macOS 27.2.1）从离播放列表末尾至少 3 个 TARGETDURATION 的分段开播，之后一直保持这个距离，`recommendedTimeOffsetFromLive` 读出来正好是 6.00 / 12.00 秒。抖音的 HLS 窗口只有 3 个整 GOP 分段，所以总从最旧那段开播。按 App 的打开方式（`OpenNativeWithOptions` 经代理）在本地模拟直播间里量：2 秒 GOP 落后 6.44 / 7.02 / 7.83 秒，4 秒 GOP 落后 12.43 / 14.05 / 15.66 秒（分段发布后 0.1 / 0.5 / 0.9 段时打开），都等于 3×TARGETDURATION 加上最新一段已发布的时长，0 卡顿。复测：`DY_TEST_LIVE_EDGE=1 go test ./internal/media -run TestLiveEdgeLag -v`。
- **逐项实测，都推不动**（HOLD-BACK 和 TARGETDURATION 两种房间都测了，其余只在 2 秒 GOP 上测）：`#EXT-X-START`（-0.5 段、-1.5 段）、`preferredForwardBufferDuration`=2、`automaticallyPreservesTimeOffsetFromLive`、`configuredTimeOffsetFromLive`（在条目就绪前设会被丢掉；就绪后设能读回 1.00，但跳到 +∞ 也不前移）；首个播放列表只给最新 1 段时，AVPlayer 会取最新段，但要等 4.3 秒才开播，落后时间不变。`EXT-X-SERVER-CONTROL:HOLD-BACK` 小于 3 个目标时长时，条目直接失败（CoreMediaErrorDomain -1002）。把 TARGETDURATION 报成一半：2 秒 GOP 少落后 2 秒，但 25 秒里卡了 4 次；4 秒 GOP 完全没变。
- **`flvLiveWindow` 没从 8 改成 4**：FLV 转出的 HLS 第一次交给播放器时只有 2 段，AVPlayer 同样要退后 3 个目标时长，窗口大小不影响起播延迟（推断，FLV 这条路径没单独量）。改小只会让卡顿后更早掉段，还会缩短不支持 Range 的 FLV 点播能往回拖的范围。
- **Windows（MSI，Windows 11 22621，`IMFMediaEngine`）同样推不动，`OpenLiveURL` 没用**：MF 总从播放列表里的第一段开播，3 段整 GOP 窗口下 2 秒 GOP 落后 7.33 秒、4 秒 GOP 落后 14.40 秒，0 卡顿。`OpenLiveURL`（`MF_MEDIA_ENGINE_REAL_TIME_MODE`）是 7.31 / 14.34，`#EXT-X-START:TIME-OFFSET=-1.5` 不论用哪种打开方式都是 7.31～7.32 / 14.29～14.38，等于没变。只有裁短首个播放列表有效，正好少一段：留 2 段是 5.29 / 10.30 秒，0 卡顿；留 1 段时 2 秒 GOP 要等 2.55 秒才开播（落后 5.49），4 秒 GOP 卡了一次 1.44 秒（落后 7.69）。所以 mygo 的 `feat/mf-realtime-mode` 不必合并，也不用接进 MyDouyin。
- **Plan B 原型的结论：HTTP-FLV 桥成 0.4 秒 fMP4 短分段 HLS，两端都能用，不需要 TLS**（一次性原型，只在临时目录，见下）。每 0.4 秒一个 `moof+mdat` 作为一段，`TARGETDURATION:1`，带 `EXT-X-MAP`，首个播放列表从最新关键帧那段开始，之后滑动窗口 8 段，走现在的明文回环 HTTP。以画面里烧录的帧号对比摄入时刻来算落后，分别在 0.1 / 0.5 / 0.9 段的时刻打开：macOS AVPlayer 落后 1.75～2.51 秒，起播 0.05～2.15 秒；Windows MF 落后 3.66～4.63 秒，起播 0.36～3.64 秒（MF 要攒约 3 秒缓冲才开播）。两端都是 0 卡顿，跑 60～70 秒也不漂移；每片随机晚到 0～0.8 秒时也一样（macOS 2.19～2.20，Windows 4.35～4.44）。关键帧离开播点超过 3×TARGETDURATION 时，AVPlayer 从非关键帧那段开始取，等下一个关键帧才出画（起播 2.15 秒，落后 1.75），能正常往下播。
- **LL-HLS 只在 macOS、并且只有 HTTP/2 加系统信任的证书才生效**：明文 HTTP/1.1 时 AVPlayer 记 `CoreMediaErrorDomain -15410 Low Latency: Server must support http2 ECN and SACK`，退回普通 HLS（落后 7.3 秒）。用钥匙串里已经受信的 CA 给 127.0.0.1 签证书走 h2，落后 1.67～1.89 秒，0 卡顿（2/4 秒 GOP，PART-TARGET 0.4、PART-HOLD-BACK 1.2，阻塞刷新和预载提示都用上了），加 0～0.8 秒抖动时是 1.79～2.43。自签证书直接失败（`NSURLErrorDomain -1202`），`AVAssetResourceLoaderDelegate` 的信任质询根本不会被调用。比短分段只快约 0.3～0.5 秒，却要给每台机器装一个受信 CA，不值得。Windows MF 完全不认 LL-HLS：不发 `_HLS_msn`，也不取 part，只按整段 fMP4 从第一段开播（落后 9.35 秒）。
- **Windows 上试过、不采用的做法**：持续推送的分块 fMP4（`video/mp4`，无长度）用 `OpenURL` 起播 3.1～4.1 秒，落后 4.85 秒，还卡 1 次 1.6 秒；用 `OpenLiveURL` 起播 12.4 秒（2 秒 GOP）或 24.3 秒（4 秒 GOP）。在短分段上用 1.2 倍速追帧，MF 会把缓冲吃空再重新攒，每次都卡一次 1.6～3.0 秒，落后也只到 3.6～4.2 秒。TARGETDURATION 报成 0 时 MF 只快 0.1～0.2 秒，AVPlayer 直接拒绝（-12642）。自定义 `IMFByteStream` 没试。
- **还没验证的部分**：直播源是预先编码的 25 fps 无 B 帧 H.264+AAC，按真实时间放出；FLV 到 fMP4 的转封装由 ffmpeg（`-c copy -frag_duration 0.4`）离线完成，没走 `flvReader`，也没拉真实的抖音 FLV（抖音的 `flv_pull_url` 目前也没解析）。弱网下 2 秒缓冲比 6 秒更容易卡，没测。网页版自己落后多少也没量，「追上网页版」是推断。Windows 是在 SSH 会话里跑的，没在桌面会话里跑。原型和复测步骤在 `/var/folders/nd/2kwqw2n51k16x_h68_16_bhr0000gn/T/proto-issue-41/README.md`（系统临时目录，会被清掉）。

## 抖音身份验证 [5014][502] 的已知局限（2026-12-02，#34）

- **没有在真验证码上复现前后对比**：抖音的验证没法按需触发，拿主人的账号去刷又有被判异常、掉登录的风险。根因来自截图取色（遮罩外 100% 是 `rgb(124,124,124)`，即 signPage 的空白页）和 macOS 27.2.1 上量到的 0×0 隐藏页；修好后已在真 WebKit 里实测：验证面板里的 douyinHome 是 900×648、`visible`；从没摆出来过的完整页也是 0×0。
- **只在「已过验证」的窗口里，被拦下的读才交给页面**：这个窗口（`KeepReplyPage`，10 分钟）也会被「回复接口回空包」打开。窗口内评论或搜索若被拦，仍会去后台页问一次，可能在隐藏页上白白挂出一个验证码；用户看到的验证总是新载入的 douyinHome，不会再拿这个验证码给用户做。
- **新建页面后的第一帧之前，页面已经开始载入**：`verify` 在 UI 线程上 `open(douyinHome)` 后，下一帧面板才给它尺寸。passVerification 的 fetch 会等视口不为 0 才发，但如果抖音在页面自己的首批请求上就挂验证码，那个验证码仍可能生在 0×0 上。页面载入要走网络，应该远长于一帧（推断，没单独计时）。

## FLV 播放与 MyTV HEVC 一键安装的已知局限（2026-12-02，#30）

- **Windows 上没有实机播过**：MSI 当天离线。FLV 转成的 HLS 用的是 DASH 已在线上使用的 MPEG-TS 桥（`muxDASHSegmentToTS`），ffmpeg 解码和 macOS AVPlayer 都实测过（`flv_test.go`、`flv_darwin_test.go`），MF 那一侧是推断。MyTV 的「一键安装」只在 headless 测试里点过。
- **直播 FLV 比原流晚几秒**：每段在过了 2 秒后的第一个关键帧处切，播放列表凑够 2 段才给播放器，延迟大约是 2 到 3 个 GOP。
- **不带 keyframes 索引的 FLV 点播会在后台整个读一遍**：边读边记录关键帧位置、切出分段，播放列表是 EVENT 型，读完才变成 VOD 并显示总时长；读完之前只能在已读的部分里拖动。流量大约是文件大小的一倍（加上播放时按 Range 取的部分）。
- **服务器不支持 Range 的 FLV 点播按直播方式播**：只保留最近 8 段，不能拖回去。
- **macOS 上 HEVC + MP3 的 FLV 没有声音**：HEVC 要转成 fMP4 给 AVPlayer，复用的 `remuxTSToFMP4` 只带 AAC。
- **直播源遇到不支持的编码（VP6、Speex 等）只显示「播放失败」**：MyTV 只对点播接住 `ErrNeedsExternalPlayer` 自动交给外部播放器。
- **「一键安装」装的一定是 HEVC 扩展**：MF 只说「找不到解码器」，不说缺哪种。MyTV 片源若是 AV1/VP9，装完会显示「扩展已经装好，但还是解不了」。

## TikTok「关注」页与个人资料的已知局限（2026-12-01，#19）

- **登录态下没实测**：本机和 ego lite 都没有 TikTok 登录。匿名实测：旧参数 `count&cursor` 回 400 `missing required fields`，补上 `pullType`、`level` 后变成 400 `login required`（字段校验已通过）；登录后能否拿到关注的视频、翻页时 `level` 的取值，要用真账号确认。
- **个人资料走主页内嵌数据兜底**：`/api/user/detail/` 匿名时对任何账号都回 200 空正文（TikTok 自己的主页也是），资料改从 WebView 里同源取 `/@handle` 的 `webapp.user-detail`，每次约 1 秒。兜底只对按 handle 查询生效。
- **别人主页的资料头部**：#65（2026-12-03）已经把作者的 `uniqueId` 从信息流、评论、搜索一路带到 `openAuthorHandle`，接口回空时会改读 `/@handle`。仍缺 handle 的是评论里的 @ 链接和合集作者（`comment_links.go`），这两处只有 secUid。
- **关注列表（「关注」页顶部那一排）**：走 `/api/user/list/?scene=21`，`maxCursor` 恒为 0、`minCursor` 接上一页，和网页版查自己关注时一样不带 secUid。匿名实测：不带 secUid 回 400 `not login`；带别人的 secUid 能拿到真实列表（`@tiktok` 的 2 个关注），返回结构已按这份数据核对过。登录后查自己这条没实测。和抖音一样登录后一次拉完，关注几千人时要翻很多页。点头像打开对方作品页，资料接口回空时也会改读 `/@handle`（见上一条）。
- **作品/喜欢标签切换时一闪而过的 `verification required (empty…)`**：同样是 profile 类接口（`post/item_list`）回空正文，匿名下 TikTok 自己的主页也是 0 个作品，没法在未登录时定位，这次没改。

## MyTV 网盘扫码登录的已知局限（2026-12-01，用饭太硬实测）

- **二维码约 40 秒就过期，播放时只弹一次**：这是饭太硬爬虫自己定的（`未扫码登录无法观看`），桌面端改不了。同一次引擎运行里再点「重试」不会再出码，所以播放失败后的「重新扫码」走订阅的配置站（`我的云盘┃配置 → 登入自己网盘`），替用户点好对应网盘，关掉登录弹窗后自动重播。没有配置站的订阅，「重新扫码」只是重试。
- **「手动推送网盘授权」在电脑上用不了**：引擎给的二维码指向 `100.64.x.x:9978`（取到了代理/虚拟网卡的地址），而 9978 只监听 127.0.0.1，手机扫了打不开。要改引擎（xiugou-tv）取地址和监听地址，MyTV 这边没动。
- **UC 二维码的链接里混着一串乱码参数**：`scan_confirm?t=&ok=&en=…&token=…`，像是引擎模拟的 `android.net.Uri` 把原查询串按两个字一段拆开了；真正的 `token`、`client_id` 还在后面，能不能扫通要拿 UC 浏览器实测。
- **扫码成功的那一步没有实测**：要用主人的手机扫，只验证到出码、过期、重新出码和关窗后重播。
- **内嵌网页登录（`tv_quark.go`）还留着**：没弹过爬虫二维码的播放失败仍走「登录夸克网盘 / 打开内置配置中心」，它们写的是 9978 的 `do=pan` 接口；饭太硬没有这个接口（返回 `not found: /proxy`），所以饭太硬一律走上面的原生扫码。

## MyTV 添加片源的已知局限（2026-12-01）

- **订阅先载入成功才保存**：添加时整份配置要在 `tvConfigTimeout` 内载入完，慢的订阅这段时间只显示「导入中…」，载入失败时不会留下记录。关掉「片源管理」不会取消正在导入的订阅，载入成功后照样会加进来；关掉「添加网盘」会放弃正在连接的网盘。
- **Windows 上「拒绝连接」的提示较笼统**：错误分类靠 `syscall.ECONNREFUSED`，Windows 的 WSAECONNREFUSED 匹配不到，会落到「连不上服务器，检查网络和地址」。只在 macOS 上实测过。

## MyYouTube 已知局限（2026-11-30）

- **起播有 4 到 24 秒是 YouTube 强制的前贴片等待**：非 Premium 账号的匿名播放流，第一个 SABR 请求带回 SNACKBAR（67 号分片）、类型 5 的上下文和等长的 backoff，网页上这段时间在放广告。账号 `shouldShowPremiumLogo:false`，TV 客户端 `/player` 返回 UNPLAYABLE，换不了身份。不要试图绕过；现在这段等待一次等完，不再因 20 秒总期限打不开。
- **Windows 不支持 YouTube 直播**：MPEG-TS 桥接是按点播的 sidx 时间轴切分的，直播会明确提示改用浏览器打开（`media.ErrSABRLiveUnsupported`）。
- **「直播」标签不能无限翻页**：直播话题墙刷完就停（约 60 条），因为直播的相关推荐大多不是直播，不适合接相关视频续页。
- **「登录验证」只确认过 macOS 能打开 Google 登录页**：WKWebView（带 Safari UA）能打开并提交登录页，但会不会被判成「不安全的浏览器」得拿真账号才验得出；Windows 的 WebView2 没试过。被拒时只能换节点重试或「在浏览器打开」。TV 登录过不了这个机器人检查：TV `/player` 不管带不带 token 都回 UNPLAYABLE「需要重新加载页面」，WEB `/player` 拒收 TV token（HTTP 400）。
- **缓冲转圈只在用户跳转后出现**：`media.Live` 不报告缓冲状态，转圈靠「在播但位置停住」判断，只在点章节、进度条、方向键、播完重播之后看（`seekWait`）；正常播放中途卡顿不显示，因为界面不会为此一直重绘。

## 跨模式历史与全局搜索的已知局限（2026-11-30）

- **服务端历史要在对应模式里登录才算进来**：抖音、B站、YouTube 的服务端历史只在已登录时并入；未登录时「历史」里只有本地记录（`~/Library/Application Support/…/Douyin/hub.json`）。抖音历史接口被要求验证时同样只显示本地部分，面板不报错。
- **抖音、YouTube 的服务端历史没有观看时间**：这两站只给顺序，所以只在本地没记过的条目排在「更早」末尾、不显示时间；本地记过的按本地时间排。
- **本地记录的门槛**：抖音/TikTok 播满 2 秒、B站/YouTube 在上报点或暂停/退出、红果在进度检查点时写入；红果和 YouTube 的续播位置来自各模式自己的存储，历史卡片只负责把条目带回播放页。
- **B站多 P 视频只记视频维度**：同一 BV 的各个分 P 共用一条记录，续播位置按最后播放的分 P 存，换 P 后从首页第一个分 P 打开。番剧按整部（`ss` 号）记一条，带最后一集的 ep 号，点开回到那一集。
