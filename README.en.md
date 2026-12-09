# MyDouyin

MyDouyin is an original desktop application that brings **Douyin, Bilibili, Hongguo, and Xiaohongshu** into one window. Its launch icon is a transparent gift box.

## Features

| Platform | Current features |
| --- | --- |
| Douyin | Browse, search, play, sign in, send text and images in direct messages, paste images, preview images, and share videos to chats. |
| Bilibili | Browse, search, play, and sign in. |
| Hongguo | Browse and play short dramas and animated dramas, with local playback progress. |
| Xiaohongshu | Browse, search, read posts, and sign in using an embedded page. |

Use the top-left menu to switch platforms. `Cmd+1` through `Cmd+4` on macOS (`Ctrl+1` through `Ctrl+4` on Windows) follow the table order. Only these four platforms can be opened in the current desktop interface.

Each platform's session is stored locally and restored when possible. An expired session requires signing in again.

## Run

Go 1.27.3 or later is required.

```sh
go run .
go test -short . ./internal/...
go tool mygo build -platform darwin/arm64 -skip-dmg -skip-notarize -o build.noindex
```

The macOS app is created at `build.noindex/darwin-arm64/MyDouyin.app`.

For local Douyin direct-message access in a browser, start the app with `MYDOUYIN_DM_PORT=8766` and open the private link printed in the log. The page listens only on `127.0.0.1` and requires the desktop app to keep running.

## Local data

Settings, history, and sessions are stored locally. The app does not automatically check for, download, or install updates. Replace the app bundle manually while retaining the local data directory.

See [LICENSE](LICENSE) for license terms.
