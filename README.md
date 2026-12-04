<p align="center"><img src="docs/images/breebly-cover.png" width="100%" alt="Breebly — Close the tab. Keep the file. Video and audio, saved on your own computer."></p>

# Breebly · Video & audio downloader

Save a workshop as a video for your next flight, or take just the audio on a walk. **Breebly puts [yt-dlp](https://github.com/yt-dlp/yt-dlp) and [FFmpeg](https://ffmpeg.org/) behind a button in Chrome and Firefox.** Pick a page or an embedded stream, choose MP4 or MP3, and the desktop companion writes the file to your folder. No Breebly account, upload, or cloud conversion service.

**[🚀 Set it up](#set-it-up)** · **[Save your first video](#save-your-first-video)** · **[📸 See the popup](#see-the-popup)** · **[🧪 Run the tests](#run-the-tests)** · **[MIT license](LICENSE)**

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

You need two pieces: the **companion** saves the file on your computer, and the **extension** adds the button to Chrome. You only need to set them up once. No WSL, terminal, or administrator password is needed.

1. **Install the companion.** [Download the Windows installer (64-bit Intel/AMD)](https://github.com/bidhata/Breebly/releases/latest/download/Breebly-Setup-Windows-x64.exe). Open `Breebly-Setup-Windows-x64.exe` from your Downloads folder and follow the setup screens. If you're updating Breebly, let any active downloads finish first.
2. **Copy the extension folder path.** On the last setup screen, copy the folder path *before* clicking **Finish**. If Chrome’s extensions page doesn’t open, type `chrome://extensions` in Chrome’s address bar and press Enter.
3. **Add the extension.** Turn on **Developer mode** at the top right. Click **Load unpacked**, paste the copied path into the folder picker, and click **Select Folder**. You should now see a **Breebly** card on the extensions page.
4. **Put the button on your toolbar.** Click Chrome’s puzzle-piece **Extensions** button, find **Breebly**, and click the pin beside it. Look for the coral icon with a cream play triangle next to the address bar. You’re ready to [save your first video](#save-your-first-video).

**Already using the installer?** After installing an update, click **Reload** on the Breebly card at `chrome://extensions`. If you previously loaded Breebly from an extracted ZIP, use **Load unpacked** with the new installer folder once.

The installer is not currently code-signed or distributed through the Chrome Web Store. Chrome’s manual approval is still required. To remove the desktop installation, use **Settings → Apps → Installed apps → Breebly**.

### Other browsers, macOS, Linux, or portable Windows kit

Download one kit with both extension folders, the companion, and **START HERE.txt**:

| Your computer | Setup kit |
| --- | --- |
| Windows (64-bit Intel/AMD) | [Portable ZIP](https://github.com/bidhata/Breebly/releases/latest/download/Breebly-windows-amd64.zip) |
| Mac | [Apple silicon](https://github.com/bidhata/Breebly/releases/latest/download/Breebly-macos-arm64.zip) · [Intel](https://github.com/bidhata/Breebly/releases/latest/download/Breebly-macos-amd64.zip) |
| Linux | [Intel/AMD 64-bit](https://github.com/bidhata/Breebly/releases/latest/download/Breebly-linux-amd64.zip) · [ARM64](https://github.com/bidhata/Breebly/releases/latest/download/Breebly-linux-arm64.zip) |

1. **Unzip the kit.** Extract the whole ZIP into a folder you can keep. Don’t run setup from inside the ZIP or move the folder after setup. On a Mac, **Apple menu → About This Mac** shows whether you have an Apple chip or an Intel processor.
2. **Set up the companion.** Finish any downloads, close your browsers, and open **Set up Breebly** in the extracted folder (`.exe` on Windows, `.command` on Mac, `.sh` on Linux). On Linux, choose **Run in Terminal** if asked. Then reopen your browser.
3. **Add the extension to your browser:**
   - **Chrome:** Type `chrome://extensions` in the address bar. Turn on **Developer mode**, click **Load unpacked**, and select the extracted **Chrome** folder. Pin Breebly from the puzzle-piece menu. To update, replace that folder’s contents with the new kit’s Chrome files and click **Reload** on the Breebly card.
   - **Firefox:** Type `about:debugging#/runtime/this-firefox` in the address bar. Click **Load Temporary Add-on…**, open the extracted **Firefox** folder, and select `manifest.json`. Firefox removes temporary add-ons when it closes; repeat this step after restarting Firefox.

## Save your first video

1. **Play the video** you want to save in Chrome or Firefox. For a page with an embedded player, press Play in that player so Breebly can find its video.
2. **Open Breebly** from the browser toolbar or Extensions menu while you’re still on that page. In the **Save** tab, leave **Video source** on **Automatic (recommended)**.
3. **Choose what to save.** Select **Video** for an MP4 with picture and sound, or **Audio only** for an MP3. Your file goes to your computer’s **Downloads** folder by default. To pick another folder, open **More options** and click **Choose…**.
4. **Click Download.** If Breebly finds several videos, choose the one you played in the **Change video source** menu that appears. The first download can take longer: the companion uses the internet to install any missing download tools (yt-dlp and FFmpeg) and checks their SHA-256 checksums. Linux also needs `tar` and `xz` for this setup.
5. **Find your file.** Open Breebly’s **Downloads** tab to see progress or click **Cancel**. When the download finishes, open **History** and click **Show in folder** beside the finished item.

**If it doesn’t work the first time:**

- **Breebly can’t find the video:** Return to the original tab, play the video for a few seconds, then open **History → Retry** so Breebly can scan that player again.
- **The site asks you to sign in:** Sign in on the site first. In Breebly’s **History**, click **Retry with my sign-in** if you want to share that sign-in for this download. Ordinary **Retry** leaves sharing off if it was off before.
- **The browser closed mid-download:** Reopen Breebly and check **History**. Use **Retry** for an interrupted item. Waiting items can continue from the queue; you don’t need to add them again.

<details>
<summary>Build from source instead</summary>

From the repository root with [Go 1.25.3+](https://go.dev/dl/), run `go build -o breebly-companion ./host/cmd/breebly-companion` (use `breebly-companion.exe` on Windows), then open that binary. On a Unix-like build machine `make package-setup` builds the binaries, packages both browser extensions, and assembles the setup kits (requires Python 3, `make`, `zip`, and `unzip`).

</details>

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

For the full end-to-end suite, run `make e2e` with Node.js, Python 3, FFmpeg, Playwright Chromium, and network access. To build distributable artifacts on a Unix-like system, use `make build-all package-extension` (requires `make` and Python 3). The [release workflow](.github/workflows/release.yml) packages tagged builds for Windows, macOS, and Linux.

---

**Found a player Breebly misses?** [Open an issue](https://github.com/bidhata/Breebly/issues) with your browser, OS, and a public example page. Leave out cookies and private media links. If Breebly helped you keep a recording you care about, a ⭐ helps the next person find it.
