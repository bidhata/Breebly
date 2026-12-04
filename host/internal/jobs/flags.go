package jobs

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

var (
	ErrUnmatchedQuote = errors.New("unmatched quote in custom flags")
	ErrBlockedFlag    = errors.New("blocked security flag")
)

// DeniedFlags lists yt-dlp options that can run programs, load code, read arbitrary files, or write
// outside the folder the user chose. This is a denylist, not a sandbox: it exists so that a pasted
// "better quality" flag string cannot turn into code execution. Entries are matched as exact names,
// as unambiguous abbreviations (yt-dlp accepts --exec-b for --exec-before-download), and, for the
// single-letter options, as attached or bundled short flags (-aFILE, -qa).
var DeniedFlags = []string{
	// run programs or load code
	"--exec",
	"--exec-before-download",
	"--postprocessor-args",
	"--ppa",
	"--use-postprocessor",
	"--external-downloader",
	"--downloader",
	"--netrc-cmd",
	"--ffmpeg-location",
	"--js-runtimes",
	"--plugin-dirs",
	"--config-location",
	"--config-locations",
	"--load-info-json",
	// read arbitrary local files
	"--batch-file",
	"-a",
	// write outside the chosen download folder
	"--output",
	"-o",
	"--paths",
	"-P",
	"--print-to-file",
}

// IsDeniedFlag reports whether a single custom-flag token is denylisted.
func IsDeniedFlag(token string) bool {
	if strings.HasPrefix(token, "--") {
		name, _, _ := strings.Cut(strings.ToLower(token), "=")
		if len(name) < 3 { // "--" alone just ends option parsing
			return false
		}
		for _, d := range DeniedFlags {
			// A token that is a prefix of a denied long option may be an abbreviation of it.
			if strings.HasPrefix(d, "--") && strings.HasPrefix(d, name) {
				return true
			}
		}
		return false
	}
	if len(token) >= 2 && token[0] == '-' {
		// argparse lets a value attach to a short option (-aFILE) and short flags bundle (-qa), so any
		// short token that mentions a denied letter is refused. Matching is case-insensitive, as it
		// always was (-A is refused like -a). This is slightly stricter than needed (-fbestaudio and
		// -p are refused; "-f bestaudio" works) but cannot be bypassed.
		return strings.ContainsAny(strings.ToLower(token[1:]), deniedShortLetters())
	}
	return false
}

func deniedShortLetters() string {
	var b strings.Builder
	for _, d := range DeniedFlags {
		if len(d) == 2 && d[0] == '-' && d[1] != '-' {
			b.WriteString(strings.ToLower(d[1:]))
		}
	}
	return b.String()
}

// TokenizeFlags parses a command line string into arguments respecting quotes and escapes.
func TokenizeFlags(input string) ([]string, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return nil, nil
	}

	var tokens []string
	var current strings.Builder
	inQuote := false
	hadQuote := false // an empty quoted token ("" or '') is still a token
	var quoteChar rune
	escaped := false

	for _, r := range input {
		if escaped {
			current.WriteRune(r)
			escaped = false
			continue
		}

		if r == '\\' {
			escaped = true
			continue
		}

		if inQuote {
			if r == quoteChar {
				inQuote = false
			} else {
				current.WriteRune(r)
			}
			continue
		}

		if r == '"' || r == '\'' {
			inQuote = true
			hadQuote = true
			quoteChar = r
			continue
		}

		if unicode.IsSpace(r) {
			if current.Len() > 0 || hadQuote {
				tokens = append(tokens, current.String())
				current.Reset()
				hadQuote = false
			}
			continue
		}

		current.WriteRune(r)
	}

	if inQuote {
		return nil, ErrUnmatchedQuote
	}
	if escaped {
		current.WriteRune('\\')
	}

	if current.Len() > 0 || hadQuote {
		tokens = append(tokens, current.String())
	}

	return tokens, nil
}

// ValidateCustomFlags tokenizes and verifies that no denylisted flags are present.
func ValidateCustomFlags(input string) ([]string, error) {
	tokens, err := TokenizeFlags(input)
	if err != nil {
		return nil, err
	}

	for _, token := range tokens {
		if IsDeniedFlag(token) {
			return nil, fmt.Errorf("%w: %s is not permitted for security reasons", ErrBlockedFlag, token)
		}
	}

	return tokens, nil
}
