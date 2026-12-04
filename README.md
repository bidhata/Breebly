<p align="center"><img src="docs/images/breebly-cover.png" width="100%" alt="Breebly — Close the tab. Keep the file. Video and audio, saved on your own computer."></p>

# Breebly · Video & audio downloader

Save a workshop as a video for your next flight, or take just the audio on a walk. **Breebly puts [yt-dlp](https://github.com/yt-dlp/yt-dlp) and [FFmpeg](https://ffmpeg.org/) behind a button in Chrome and Firefox.** Pick a page or an embedded stream, choose MP4 or MP3, and the desktop companion writes the file to your folder. No Breebly account, upload, or cloud conversion service.

**[🚀 Set it up](#set-it-up)** · **[📸 See the popup](#see-the-popup)** · **[🧪 Run the tests](#run-the-tests)** · **[MIT license](LICENSE)**

## Why Breebly?

**Two browsers. Two queues. One history.** Start a download in Chrome and open Breebly in Firefox. Firefox can see the job without claiming it, cancelling it, or reporting that it crashed. Each browser keeps its own **Downloads at once** setting. Each companion holds an OS lock for the jobs it owns; the lock goes away if the process dies.

| When this happens… | What Breebly does |
| --- | --- |
| 🔍 **The player has no download link.** | Try the page itself, or play the video and pick an HLS, DASH, MP4, or WebM source detected in that tab. The companion can merge separate audio and video tracks locally. |
| 🔐 **Your members-only workshop asks you to sign in.** | Try the download normally first. If the site requires a login, **Retry with my sign-in** lets you opt in for that download. An ordinary retry never turns cookie sharing on by itself. |
| 🔖 **You restart the browser halfway through a list.** | Waiting items keep their order. Before starting anything, Breebly checks what the companion already knows. An interrupted item offers **Retry** instead of silently starting a second copy. |
| 🎧 **You want three talks from a long playlist.** | Choose **Audio only**, open **More options**, and enter a range such as `2-3, 7`. Save the selection in its own folder. No need to copy each URL into a terminal. |

Unlike a paste-a-link converter, Breebly can see media requests made by the tab you’re watching. Unlike running yt-dlp by hand, it remembers your queue and gives you a way back to the file: **History → Show in folder**. Site and format support depend on the source. DRM-protected media is not supported.

## See the popup

| **Save** | **Downloads** | **History** |
| :---: | :---: | :---: |
| [![Save tab showing video, audio-only, and quality choices](docs/images/save.png)](docs/images/save.png) | [![Downloads tab showing an MP4 in progress and an MP3 waiting](docs/images/downloads.png)](docs/images/downloads.png) | [![History tab offering Retry with my sign-in and Show in folder](docs/images/history.png)](docs/images/history.png) |

*Captured from the extension in Chromium with example media and job data. Select any screenshot to enlarge it.*

## Set it up

Breebly has **two parts**: the browser extension finds media; the desktop companion downloads it. Both are in this repository. The instructions below work from source; check [Releases](https://github.com/bidhata/Breebly/releases) for packaged builds when available.

### 1. Build and open the companion once

Install [Go 1.25.3 or newer](https://go.dev/dl/), clone the repository, and open a terminal in it:

```sh
git clone https://github.com/bidhata/Breebly.git
cd Breebly
```

**macOS / Linux**

```sh
go build -o breebly-companion ./host/cmd/breebly-companion
./breebly-companion
```

**Windows (PowerShell)**

```powershell
go build -o breebly-companion.exe ./host/cmd/breebly-companion
.\breebly-companion.exe
```

Opening the companion in a terminal installs a copy in your user folder and registers it with supported browsers. **On macOS**, install FFmpeg with `brew install ffmpeg`. On supported Windows and Linux architectures, Breebly can fetch missing tools on first use and checks the downloads against published SHA-256 checksums. Linux needs `tar` with `xz` support for the FFmpeg archive. Existing tools on your `PATH` can also be used.

### 2. Load the extension

| Browser | From the cloned repository |
| --- | --- |
| **Chrome** | Copy the `extension/` directory to a folder of your choice. In that copy, duplicate `manifest_chrome.json` as `manifest.json`. Open `chrome://extensions`, enable **Developer mode**, select **Load unpacked**, and choose the copied folder. The included manifest key fixes the extension ID. |
| **Firefox** | Make a separate copy of `extension/` and duplicate `manifest_firefox.json` as `manifest.json` in it. Open `about:debugging#/runtime/this-firefox`, select **Load Temporary Add-on…**, then choose that `manifest.json`. Firefox removes temporary add-ons when it exits; reload it for your next development session. |

### 3. Save your first file

Restart the browser after companion setup. Open a video you own or have permission to save, click Breebly, and look for **Connected**. Choose **Video** or **Audio only**, then **Download**. If the embedded player is the source you want, start playback and reopen the popup to see **Other media found on this page**.

<details>
<summary><strong>Companion not connected?</strong></summary>

Open the companion once from an interactive terminal, restart the browser, and press **Check again** in the popup. To inspect registration, run `./breebly-companion --diagnostic` (Windows: `.\breebly-companion.exe --diagnostic`). For a custom Chrome extension ID, register it with `--install --chrome-id YOUR_EXTENSION_ID`. Use `--uninstall` to remove the host registration.

</details>

## What “local” means here

The extension talks to the Go companion through the browser’s **Native Messaging** channel. The companion contacts the media site directly and runs yt-dlp and FFmpeg on your computer. Breebly runs no download relay and sends no telemetry. Media sites still receive the requests needed to serve your file; first-run tool installation and update checks also use the network.

Browser sign-in sharing is **off by default**. When enabled, Breebly asks the browser for cookies applicable to the selected URL; HTTPS YouTube pages also use the Google Accounts URL for sign-in. The queue saves your preference, **never the cookie file**. If you provided a file manually and restart before the job runs, Breebly asks you to select it again. [Privacy details](PRIVACY.md) · [Security policy](SECURITY.md)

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
