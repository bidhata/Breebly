# Privacy Policy

**Breebly** is designed on a local-first, privacy-respecting architecture.

1. **Local Data Processing:**
   - The companion requests media directly from the source site and writes the download on your computer. Breebly does not relay requests through its own servers.
   - We do not operate remote servers, tracking services, databases, or user accounts.

2. **Browser Permissions & Cookies:**
   - The extension requests access to the active tab to read URLs and media stream requests.
   - Session cookies are only extracted when explicitly enabled to authenticate downloads on sites where the user is authorized.
   - The companion uses temporary local cookie files and attempts to delete them when the job ends. A later startup also checks for stale files after a crash.
   - Cookies and authentication headers are never written to application logs.

3. **Log Privacy:**
   - Application logs stored locally at `<UserConfigDir>/Breebly/logs/host.log` are sanitized to redact authorization tokens, cookies, passwords, and sensitive signed URL query parameters.
