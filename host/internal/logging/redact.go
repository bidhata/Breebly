package logging

import (
	"regexp"
	"strings"
)

var (
	// Authorization header: keep the scheme word, hide the credential (any common scheme, or a bare token).
	authHeaderRegex = regexp.MustCompile(`(?i)(authorization\s*[:=]\s*(?:(?:bearer|basic|token|digest|negotiate|ntlm|hmac|oauth)\s+)?)[^\s"',;]+`)
	bearerRegex     = regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9_\-\.~+/=]+`)

	// Cookie / Set-Cookie headers and assignments: everything to the end of the line (values may be quoted).
	cookieAssignRegex = regexp.MustCompile(`(?i)(cookie\s*[:=]\s*)[^\r\n]+`)

	// scheme://user:password@host
	userinfoRegex = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.\-]*://[^/\s:@"']+:)[^@\s/"']+@`)

	// name=value pairs anywhere in text: URL query strings, fragments, form bodies, log lines.
	// Works on malformed URLs too (a bad %-escape must not stop redaction).
	pairRegex = regexp.MustCompile(`([A-Za-z0-9_.\-]+)=([^&\s"'<>#;\\]*)`)

	// "name": "value" in JSON.
	jsonStringRegex = regexp.MustCompile(`"([^"\\]{1,64})"\s*:\s*"((?:[^"\\]|\\.)*)"`)

	// A parameter or field whose name (ignoring case, '-' and '_') contains one of these holds a secret.
	// Deliberately broad: over-redacting a diagnostic log is cheap, leaking a session is not.
	sensitiveKeyFragments = []string{
		"token", "secret", "signature", "sig", "pass", "pwd", "credential", "session", "auth", "jwt",
		"policy", "hdnts", "key", "cookie", "expires",
	}
)

var keySeparators = strings.NewReplacer("-", "", "_", "")

const redacted = "[REDACTED]"

func isSensitiveKey(name string) bool {
	n := keySeparators.Replace(strings.ToLower(name))
	for _, f := range sensitiveKeyFragments {
		if strings.Contains(n, f) {
			return true
		}
	}
	return false
}

// RedactString scrubs credentials, auth tokens, cookies, and sensitive parameters from log text.
func RedactString(input string) string {
	if input == "" {
		return ""
	}

	s := input
	if strings.Contains(s, `"`) {
		s = jsonStringRegex.ReplaceAllStringFunc(s, func(m string) string {
			sub := jsonStringRegex.FindStringSubmatch(m)
			if isSensitiveKey(sub[1]) {
				return `"` + sub[1] + `": "` + redacted + `"`
			}
			return m
		})
	}
	hasAssignment := strings.ContainsAny(s, ":=")
	if hasAssignment {
		s = authHeaderRegex.ReplaceAllString(s, "${1}"+redacted)
	}
	// A bare Bearer credential needs no punctuation, even in otherwise plain text.
	if bearerRegex.MatchString(s) {
		s = bearerRegex.ReplaceAllString(s, "${1}"+redacted)
	}
	if hasAssignment {
		s = cookieAssignRegex.ReplaceAllString(s, "${1}"+redacted)
	}
	if strings.Contains(s, "://") {
		s = userinfoRegex.ReplaceAllString(s, "${1}"+redacted+"@")
	}

	// Netscape cookie lines: 7 tab-separated fields (domain, flag, path, secure, expiry, name, value).
	// A "#HttpOnly_" prefix marks a real cookie, not a comment.
	if strings.Contains(s, "\t") {
		lines := strings.Split(s, "\n")
		for i, line := range lines {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "#") && !strings.HasPrefix(trimmed, "#HttpOnly_") {
				continue
			}
			if parts := strings.Split(line, "\t"); len(parts) >= 7 {
				parts[6] = "[REDACTED_COOKIE_VALUE]"
				lines[i] = strings.Join(parts, "\t")
			}
		}
		s = strings.Join(lines, "\n")
	}
	if !strings.Contains(s, "=") {
		return s
	}

	return pairRegex.ReplaceAllStringFunc(s, func(m string) string {
		key, value, _ := strings.Cut(m, "=")
		if !isSensitiveKey(key) || strings.HasPrefix(value, redacted) {
			return m
		}
		return key + "=" + redacted
	})
}
