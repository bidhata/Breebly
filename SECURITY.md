# Security Policy

## Supported Versions

Only the latest release is actively supported for security updates.

| Version | Supported          |
| ------- | ------------------ |
| 1.0.x   | :white_check_mark: |

## Security Principles

1. **Privilege Boundary:** The browser extension communicates with the native host through length-prefixed JSON on `stdin`/`stdout`.
2. **Safe Execution:** The host executes `yt-dlp` using direct process execution (`exec.CommandContext`). Invocation through shell wrappers (`sh`, `bash`, `cmd.exe`) is strictly prohibited.
3. **Flag Denylist:** User-supplied custom arguments are tokenized and checked against a denylist that blocks options that run programs (`--exec`, `--exec-before-download`, `--ppa`, `--downloader`, `--netrc-cmd`, `--ffmpeg-location`, `--js-runtimes`), load code or configuration (`--plugin-dirs`, `--config-locations`, `--load-info-json`), read arbitrary files (`-a`) or write outside the chosen folder (`-o`, `--paths`, `--print-to-file`). Abbreviations (`--exec-b`) and attached or bundled short forms (`-aFILE`, `-qa`) are refused too. It is a denylist, not a sandbox.
4. **Temporary Credential Protection:** Session cookies are written to temporary files with owner-only permissions (`0600` on Unix) and removed on normal job exit. Cleanup after abrupt termination is best effort at subsequent startup.
5. **No Telemetry / No Remote Control:** The application has no external analytics, remote tracking, or remote control endpoints.

## Reporting a Vulnerability

If you discover a security issue, please do not report it publicly on GitHub Issues. Use GitHub Private Vulnerability Reporting: https://github.com/bidhata/Breebly/security/advisories/new
