# Privacy Policy

**Breebly** is designed on a local-first, privacy-respecting architecture.

1. **Local Data Processing:**
   - All extraction requests, media URLs, headers, and downloads remain on your local computer.
   - We do not operate remote servers, tracking services, databases, or user accounts.

2. **Browser Permissions & Cookies:**
   - The extension requests access to the active tab to read URLs and media stream requests.
   - Session cookies are only extracted when explicitly enabled to authenticate downloads on sites where the user is authorized.
   - Cookies are stored only in temporary local files during active downloads and immediately deleted.
   - Cookies and authentication headers are never written to application logs.

3. **Log Privacy:**
   - Application logs stored locally at `<UserConfigDir>/Breebly/logs/host.log` are sanitized to redact authorization tokens, cookies, passwords, and sensitive signed URL query parameters.
