# MyEnjoy

[简体中文](README.md) | English

MyEnjoy is a desktop application that brings **Douyin, Bilibili, Hongguo, Xiaohongshu, Baidu Tieba, and Zhihu** into one window. Its launch icon is a transparent gift box.

## Screenshot

Hongguo content browsing and the platform switcher:

![MyEnjoy Hongguo content grid and platform switcher](docs/screenshots/myenjoy-overview.png)

## Features

| Platform | Current features |
| --- | --- |
| Douyin | Browse, search, play, sign in, send text and images in direct messages, paste images, preview images, share videos to chats, and access the official Creator Center for publishing. |
| Bilibili | Browse, search, play, and sign in. |
| Hongguo | Browse and play short dramas and animated dramas, with local playback progress. |
| Xiaohongshu | Browse, search, read posts, and sign in using a tablet-style embedded page with in-app navigation. |
| Baidu Tieba | Browse forums and threads and sign in using a tablet-style embedded page with in-app navigation. |
| Zhihu | Browse questions, answers, columns, and search, and sign in through an embedded page with a responsive tablet-style layout and in-app navigation. |

Use the top-left menu to switch platforms. `Cmd+1` through `Cmd+6` on macOS (`Ctrl+1` through `Ctrl+6` on Windows) follow the table order.

In Douyin, click **Publish** in the top-right corner to open the official Creator Center within the app. Sign in, choose a file, enter the post details, and confirm publication on the official page. **Back to browsing** preserves the current publishing page. Switching Douyin accounts or quitting the app closes it, so save unfinished work using the official draft feature first. Xiaohongshu's publishing page also opens inside the app; on macOS, a Safari browser identifier improves browser-version recognition while preserving the official publishing layout and capability checks. Actual uploads and publication still require verification after signing in.

Each platform's session is stored locally and restored when possible. An expired session requires signing in again.

The fifth platform is Baidu Tieba, opened in an embedded WebView with `⌘5` / `Ctrl+5`. To customize it, edit `internal/app/webplatform/config.json`, place a PNG icon in the same directory, and rebuild. See the [configuration guide](internal/app/webplatform/README.md).

## Run

On macOS 13 or later, download the [MyEnjoy 1.0.1 universal DMG](https://github.com/yyyhhhcao/SoftwareSets/releases/download/v1.0.1/myenjoy-1.0.1.dmg) for Apple Silicon and Intel Macs. Open the DMG and drag MyEnjoy.app to Applications. This release is not notarized by Apple, so macOS may require you to allow it in Security settings on first launch.

For 64-bit Windows 10 or 11, download the standalone [MyEnjoy 1.0.1 EXE](https://github.com/yyyhhhcao/SoftwareSets/releases/download/v1.0.1/MyEnjoy-1.0.1-windows-x64.exe). It is unsigned, so Windows may display a security warning. It has not yet been launched on a Windows machine for verification.

Go 1.27.3 or later is required.

```sh
go run .
go test -short . ./internal/...
go tool mygo build -platform darwin/universal -skip-notarize -o build.noindex
```

The DMG and app are created in `build.noindex/darwin-universal/`.

For local Douyin direct-message access in a browser, start the app with `MYDOUYIN_DM_PORT=8766` and open the private link printed in the log. The page listens only on `127.0.0.1` and requires the desktop app to keep running.

## Local data

Settings, history, and sessions are stored locally. The app does not automatically check for, download, or install updates. Replace the app bundle manually while retaining the local data directory.

See [LICENSE](LICENSE) for license terms.
