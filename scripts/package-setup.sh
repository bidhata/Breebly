#!/bin/sh
# Assemble one downloadable folder per desktop architecture from the existing release artifacts.
set -eu
dist=$(cd "${1:-dist}" && pwd)
work=$(mktemp -d "$dist/.setup-XXXXXX")
trap 'rm -rf "$work"' EXIT
for platform in windows-amd64 macos-amd64 macos-arm64 linux-amd64 linux-arm64; do
    folder="$work/Breebly-$platform"
    mkdir -p "$folder/Chrome" "$folder/Firefox"
    unzip -q "$dist/extension-chrome.zip" -d "$folder/Chrome"
    unzip -q "$dist/extension-firefox.zip" -d "$folder/Firefox"
    case $platform in
        windows-*)
            cp "$dist/breebly-companion-$platform.exe" "$folder/Set up Breebly.exe"
            launcher='Set up Breebly.exe' ;;
        *)
            cp "$dist/breebly-companion-$platform" "$folder/breebly-companion"
            chmod +x "$folder/breebly-companion"
            case $platform in macos-*) launcher='Set up Breebly.command';; *) launcher='Set up Breebly.sh';; esac
            cat > "$folder/$launcher" <<'LAUNCH'
#!/bin/sh
cd "$(dirname "$0")" || exit 1
exec ./breebly-companion --setup
LAUNCH
            chmod +x "$folder/$launcher" ;;
    esac
    cat > "$folder/START HERE.txt" <<GUIDE
Breebly — save a video from your browser

1. Extract the whole ZIP to a folder you want to keep. Close your browsers and open
   "$launcher". On Linux, choose Run in Terminal if your file manager asks.
2. In Chrome, open chrome://extensions, enable Developer mode, click Load unpacked,
   and select the Chrome folder inside this kit. If upgrading, replace the contents
   of your previously loaded Chrome folder with these and press Reload instead.
   In Firefox, open about:debugging#/runtime/this-firefox, click Load Temporary
   Add-on, and select Firefox/manifest.json. Reload after restarting Firefox.
3. Play the video, open Breebly, and click Download. Leave Video source on Automatic.
   The first download may take longer while Breebly installs its media tools.

No Go, command-line flags, or manual cookie export required. Browser sign-in
sharing is off unless you choose it. DRM-protected video is not supported.
GUIDE
    (cd "$work" && zip -qr "Breebly-$platform.zip" "Breebly-$platform")
    mv "$work/Breebly-$platform.zip" "$dist/"
done
