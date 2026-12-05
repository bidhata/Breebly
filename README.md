<p align="center"><img src="docs/images/breebly-cover.png" width="100%" alt="Breebly — Close the tab. Keep the file. Video and audio, saved on your own computer."></p>

# Breebly · Video & audio downloader

Save a workshop as a video for your next flight, or take just the audio on a walk. **Breebly puts [yt-dlp](https://github.com/yt-dlp/yt-dlp) and [FFmpeg](https://ffmpeg.org/) behind a button in Chrome and Firefox.** Pick a page or an embedded stream, choose MP4 or MP3, and the desktop companion writes the file to your folder. No Breebly account, upload, or cloud conversion service.

**[🚀 Set it up](#set-it-up)** · **[📸 See the popup](#see-the-popup)** · **[🧪 Run the tests](#run-the-tests)** · **[MIT license](LICENSE)**

## Why Breebly?

**Two browsers. Two queues. One history.** Start a download in Chrome and open Breebly in Firefox. Firefox can see the job without claiming it, cancelling it, or reporting that it crashed. Each browser keeps its own **Downloads at once** setting. Each companion holds an OS lock for the jobs it owns; the lock goes away if the process dies.

| When this happens… | What Breebly does |
| --- | --- |
| 🔍 **The player has no download link.** | Play the video and press Download. Breebly looks for the playing media or its playlist in that tab, including embedded players. The companion can merge separate audio and video tracks locally. |
| 🔐 **Your members-only workshop asks you to sign in.** | Try the download normally first. If the site requires a login, **Retry with my sign-in** lets you opt in for that download. An ordinary retry never turns cookie sharing on by itself. |
| 🔖 **You restart the browser halfway through a list.** | Waiting items keep their order. Before starting anything, Breebly checks what the companion already knows. An interrupted item offers **Retry** instead of silently starting a second copy. |
| 🎧 **You want three talks from a long playlist.** | Choose **Audio only**, open **More options**, and enter a range such as `2-3, 7`. Save the selection in its own folder. No need to copy each URL into a terminal. |

Unlike a paste-a-link converter, Breebly can see media requests made by the tab you’re watching. Unlike running yt-dlp by hand, it remembers your queue and gives you a way back to the file: **History → Show in folder**. Site and format support depend on the source. Breebly cannot save DRM-protected media. When the downloader explicitly reports DRM, **History → Open on streaming service** returns to the original page, if recorded. Use the service’s own app for offline viewing when it offers that option.

## See the popup

| **Save** | **Downloads** | **History** |
| :---: | :---: | :---: |
| [![Save tab showing video, audio-only, and quality choices](docs/images/save.png)](docs/images/save.png) | [![Downloads tab showing an MP4 in progress and an MP3 waiting](docs/images/downloads.png)](docs/images/downloads.png) | [![History tab offering Retry with my sign-in and Show in folder](docs/images/history.png)](docs/images/history.png) |

*Captured from the extension in Chromium with example media and job data. Select any screenshot to enlarge it.*

## Set it up

### Windows + Chrome

**[Download Breebly for Windows (x64)](https://github.com/bidhata/Breebly/releases/latest/download/Breebly-Setup-Windows-x64.exe)** and run it. One installer puts the companion and extension in a permanent folder for your Windows account. No ZIP, terminal, or administrator password. If you’re updating, finish any running downloads first.

1. On the last setup screen, copy the Chrome folder path and click **Finish** to open Chrome’s extensions page.
2. Turn on **Developer mode**, click **Load unpacked**, and paste the path. Use **Load unpacked** once when moving from an old extracted ZIP; for later updates from this installer, just click **Reload** on Breebly.
3. Open Chrome’s **Extensions** (puzzle piece) menu and **pin Breebly**. Look for the coral pocket with the cream play triangle. Play a video, open Breebly and press **Download**.

The installer is not currently code-signed or distributed through the Chrome Web Store. Chrome’s manual approval is still required. To remove the desktop installation, use **Settings → Apps → Installed apps → Breebly**.

### Other browsers, macOS, Linux, or portable Windows kit

Download one kit with both extension folders, the companion, and **START HERE.txt**:

| Your computer | Setup kit |
| --- | --- |
| Windows (64-bit Intel/AMD) | [Portable ZIP](https://github.com/bidhata/Breebly/releases/latest/download/Breebly-windows-amd64.zip) |
| Mac | [Apple silicon](https://github.com/bidhata/Breebly/releases/latest/download/Breebly-macos-arm64.zip) · [Intel](https://github.com/bidhata/Breebly/releases/latest/download/Breebly-macos-amd64.zip) |
| Linux | [Intel/AMD 64-bit](https://github.com/bidhata/Breebly/releases/latest/download/Breebly-linux-amd64.zip) · [ARM64](https://github.com/bidhata/Breebly/releases/latest/download/Breebly-linux-arm64.zip) |

1. **Extract the whole ZIP** to a folder you can keep. Close your browsers and open **Set up Breebly** inside it. On Linux, use **Run in Terminal** for the `.sh` launcher. Setup registers the companion for your user account. On first use it downloads missing yt-dlp and FFmpeg tools and verifies their SHA-256 checksums. Internet access is required; Linux FFmpeg extraction uses `tar` and `xz`.
2. **Enable the extension once in Chrome:** open `chrome://extensions`, enable **Developer mode**, click **Load unpacked**, and select the kit’s **Chrome** folder. To update an existing unpacked copy, replace its files with the new Chrome folder’s contents and click **Reload**. **Firefox:** open `about:debugging#/runtime/this-firefox`, click **Load Temporary Add-on…**, and select `Firefox/manifest.json`. This is a temporary install; Firefox requires reloading it after a browser restart.
3. **Play the video, open Breebly, click Download.** Leave **Video source** on **Automatic**. Breebly checks the player and the media requested in that tab. If no source is visible, Breebly tries the page itself. If it finds several possible videos, it opens **Change video source** so you can choose. For a failed source lookup, open **History → Retry** on the original tab to scan the player again. To save a whole playlist, use **More options**.

<details>
<summary>Build from source instead</summary>

From the repository root with [Go 1.25.3+](https://go.dev/dl/), run `go build -o breebly-companion ./host/cmd/breebly-companion` (use `breebly-companion.exe` on Windows), then open that binary. On a Unix-like build machine `make package-setup` builds the binaries, packages both browser extensions, and assembles the setup kits (requires `make`, `zip`, and `unzip`).

</details>

<details>
<summary><strong>Companion not connected?</strong></summary>

Open the companion once from an interactive terminal, restart the browser, and press **Check again** in the popup. To inspect registration, run `./breebly-companion --diagnostic` (Windows: `.\breebly-companion.exe --diagnostic`). For a custom Chrome extension ID, register it with `--install --chrome-id YOUR_EXTENSION_ID`. Use `--uninstall` to remove the host registration.

</details>

## What “local” means here

The extension talks to the Go companion through the browser’s **Native Messaging** channel. The companion contacts the media site directly and runs yt-dlp and FFmpeg on your computer. Breebly runs no download relay and sends no telemetry. Media sites still receive the requests needed to serve your file; first-run tool installation and update checks also use the network.

Browser sign-in sharing is **off by default**. When enabled, Breebly asks the browser for cookies applicable to the selected URL; HTTPS YouTube pages also use the Google Accounts URL for sign-in. The queue saves your preference, **never the cookie file**. If you provided a file manually and restart before the job runs, Breebly asks you to select it again. [Privacy details](PRIVACY.md) · [Security policy](SECURITY.md)

## Project sponsor

Breebly is free. If your company would like to support its development, [sponsor the project](SPONSORSHIP.md).

## Run the tests

```sh
go test -race ./...
node --test scripts/prop/
node scripts/test_extension_cookies.js
```

Two tests worth reading: [the real-browser sign-in test](scripts/e2e_browser_login.js) checks that a local members-only clip stays inaccessible when sharing is off and downloads byte-for-byte when you opt in. [The crash-recovery test](host/internal/storage/store_test.go) starts a second process, verifies that its running job survives a history refresh, then kills the owner and checks that the job becomes *interrupted*.

For the full end-to-end suite, run `make e2e` with Node.js, Python 3, FFmpeg, Playwright Chromium, and network access. To build distributable artifacts on a Unix-like system, use `make build-all package-extension` (requires `make` and `zip`). The [release workflow](.github/workflows/release.yml) packages tagged builds for Windows, macOS, and Linux.

---

**Found a player Breebly misses?** [Open an issue](https://github.com/bidhata/Breebly/issues) with your browser, OS, and a public example page. Leave out cookies and private media links. If Breebly helped you keep a recording you care about, a ⭐ helps the next person find it.
