package obs

import (
	"net"
	"regexp"
	"strings"
	"unicode/utf8"
)

// filtered replaces a value whose key names a secret, and secrets found inside text.
const filtered = "[Filtered]"

// Placeholders for personal data found inside text.
const (
	emailMark = "[email]"
	ipMark    = "[ip]"
	jwtMark   = "[jwt]"
)

// maxValueRunes caps a scrubbed string value; maxStackBytes caps a panic stack.
const (
	maxValueRunes = 2048
	maxStackBytes = 8192
	truncatedMark = "…[truncated]"
)

// secretKeyParts: a log or span attribute key containing one of these (case-insensitive, camelCase and kebab-case
// normalised to snake_case) has its whole value replaced by [Filtered].
var secretKeyParts = []string{"token", "secret", "password", "passwd", "authorization", "cookie", "api_key", "apikey",
	"private_key", "credential", "body", "payload", "email", "phone", "card", "iban", "csrf", "xsrf"}

// secretKeysExact are whole keys the service must never log the value of: message content and recipients, even if such a
// field is logged by mistake.
var secretKeysExact = map[string]bool{"subject": true, "html": true, "text": true, "body_text": true, "recipients": true,
	"to": true, "reply_to": true}

// counterSuffixes: a number under a secret-looking key with one of these suffixes is a count or a measure, not a
// secret (token_count, body_bytes).
var counterSuffixes = []string{"_count", "_total", "_ms", "_s", "_seconds", "_bytes", "_size", "_len"}

// normalizeKey: "apiKey" → "api_key", "X-Api-Key" → "x_api_key".
func normalizeKey(k string) string {
	var b strings.Builder
	b.Grow(len(k) + 4)
	for i := 0; i < len(k); i++ {
		c := k[i]
		switch {
		case c >= 'A' && c <= 'Z':
			if i > 0 {
				p := k[i-1]
				if (p >= 'a' && p <= 'z') || (p >= '0' && p <= '9') {
					b.WriteByte('_')
				}
			}
			b.WriteByte(c + ('a' - 'A'))
		case c == '-':
			b.WriteByte('_')
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// secretKey reports whether the value under key k is replaced as a whole.
func secretKey(k string) bool {
	n := normalizeKey(k)
	if secretKeysExact[n] {
		return true
	}
	for _, p := range secretKeyParts {
		if strings.Contains(n, p) {
			return true
		}
	}
	return false
}

func counterKey(k string) bool {
	n := normalizeKey(k)
	for _, s := range counterSuffixes {
		if strings.HasSuffix(n, s) {
			return true
		}
	}
	return false
}

// How far a secret name=value pair's value is masked in free text.
const (
	maskNone  = iota
	maskToken // one token: up to whitespace, a quote, & , ; ) ] } < >
	maskField // the rest of the field: up to , ; & or a line break ("password: correct horse battery")
	maskLine  // the rest of the line (Cookie / Set-Cookie headers: "a=1; b=2")
)

var codeNames = map[string]bool{"code": true, "auth_code": true, "otp_code": true, "verification_code": true,
	"reset_code": true, "authorization_code": true}

// textSecret classifies a name found before "=" or ":" in free text.
func textSecret(name string) int {
	n := strings.TrimLeft(strings.ReplaceAll(normalizeKey(name), ".", "_"), "_0123456789")
	switch {
	case codeNames[n]:
		return maskToken
	case strings.Contains(n, "cookie"):
		return maskLine
	case strings.Contains(n, "authorization"), strings.Contains(n, "password"), strings.Contains(n, "passwd"),
		strings.Contains(n, "passphrase"), strings.Contains(n, "credential"), strings.Contains(n, "secret"),
		n == "pwd", strings.HasSuffix(n, "_pwd"):
		return maskField
	case strings.Contains(n, "token"), strings.Contains(n, "api_key"), strings.Contains(n, "apikey"),
		strings.Contains(n, "private_key"), strings.Contains(n, "signature"), strings.Contains(n, "session"),
		strings.Contains(n, "csrf"), strings.Contains(n, "xsrf"),
		n == "sig", n == "key", strings.HasSuffix(n, "_key"),
		n == "otp", strings.HasPrefix(n, "otp_"), strings.HasSuffix(n, "_otp"):
		return maskToken
	}
	return maskNone
}

// Every pattern is RE2 (linear time) and every scanner is linear: log input can be attacker-sized.
var (
	// scheme://user:password@ → scheme://[Filtered]@
	userInfoRe = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^/\s@]+@`)
	// The query string of an absolute or relative URL: "https://h/p?a=1" / "/cb?code=1" → "?[Filtered]".
	queryRe = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://[^\s/?#"'<>]+(?:/[^\s?#"'<>]*)?|/[^\s?#"'<>]*)\?[^\s#"'<>]+`)
	jwtRe   = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{2,}\.[A-Za-z0-9_-]{2,}\.[A-Za-z0-9_-]*`)
	// A bare token secret (oobs_..., or kbms_... from earlier releases) anywhere in the text.
	tokenSecretRe = regexp.MustCompile(`\b(?:oobs|kbms)_(?:live|test)_[A-Za-z0-9_-]{16,}`)
	// Credentials after an authentication scheme. Digest parameters run to the end of the line; a "Token" credential
	// must look like one (16+ characters), so "token revoked" stays.
	authSchemeRe = regexp.MustCompile(`(?i)\b(?:(?:bearer|basic)\s+[A-Za-z0-9._~+/=-]+|token\s+[A-Za-z0-9._~+/=-]{16,}|digest\s+[^\r\n]+)`)
	// A name followed by = or :, with optional quotes around it (query strings, error texts, JSON).
	pairNameRe = regexp.MustCompile(`(["']?)([A-Za-z0-9_][A-Za-z0-9_.-]*)(["']?)[ \t]*[=:][ \t]*`)
	emailRe    = regexp.MustCompile(`[A-Za-z0-9._%+-]+(?:@|%40)[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`)
	ipv4Re     = regexp.MustCompile(`\b(?:(?:25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])\.){3}(?:25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])\b`)
	// Postgres DETAIL: "Key (email)=(a@b.c) already exists."
	pgKeyRe = regexp.MustCompile(`(?i)\bkey \([^)\n]*\)=\(`)
)

// pgFailingRow starts the Postgres DETAIL of a constraint violation, followed by the whole row.
const pgFailingRow = "Failing row contains ("

// scrubString masks secrets and personal data inside a string and caps it at maxValueRunes characters. The input is
// cut before scrubbing (bounded work), back to a separator so a secret is never split across the cut.
func scrubString(s string) string {
	return capRunes(scrubText(preCap(s, maxValueRunes*4)), maxValueRunes)
}

// preCap cuts s to at most n bytes, back to the last whitespace or separator.
func preCap(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := s[:n]
	if i := strings.LastIndexAny(cut, " \t\r\n,;&"); i > n/2 {
		cut = cut[:i]
	}
	return strings.ToValidUTF8(cut, "") + truncatedMark
}

// scrubText is scrubString without the length caps (a panic stack is capped by the caller).
func scrubText(s string) string {
	if s == "" {
		return s
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "�")
	}
	if strings.Contains(s, "://") {
		s = userInfoRe.ReplaceAllString(s, "${1}"+filtered+"@")
	}
	if strings.Contains(s, "?") {
		s = queryRe.ReplaceAllString(s, "${1}?"+filtered)
	}
	if strings.Contains(s, "eyJ") {
		s = jwtRe.ReplaceAllString(s, jwtMark)
	}
	if strings.Contains(s, "oobs_") || strings.Contains(s, "kbms_") {
		s = tokenSecretRe.ReplaceAllString(s, filtered)
	}
	s = maskPostgres(s)
	s = authSchemeRe.ReplaceAllStringFunc(s, func(m string) string {
		return m[:strings.IndexAny(m, " \t\r\n")] + " " + filtered
	})
	if strings.ContainsAny(s, "=:") {
		s = maskPairs(s)
	}
	if strings.Contains(s, "@") || strings.Contains(s, "%40") {
		s = emailRe.ReplaceAllString(s, emailMark)
	}
	if strings.Contains(s, ":") {
		s = replaceIPv6(s)
	}
	if strings.Contains(s, ".") {
		s = ipv4Re.ReplaceAllString(s, ipMark)
	}
	return s
}

// maskPairs replaces the value of every name=value / name: value pair whose name is secret (textSecret). A quoted
// value is masked inside its quotes; an unquoted one up to the end its name's class allows.
func maskPairs(s string) string {
	ms := pairNameRe.FindAllStringSubmatchIndex(s, -1)
	var b strings.Builder
	last := 0
	for _, m := range ms {
		start, end := m[0], m[1]
		if start < last || end >= len(s) {
			continue // inside a value already masked, or no value
		}
		// The name starts at any word byte, so a match always covers the whole name ("_secret", "x_password",
		// "1token"); a leading "." or "-" ("--password=x") is not part of it and does not hide it.
		name := s[m[4]:m[5]]
		if strings.HasSuffix(name, ".go") {
			continue // a stack frame's file:line
		}
		mode := textSecret(name)
		if mode == maskNone {
			continue
		}
		vEnd := valueEnd(s, end, mode)
		v := s[end:vEnd]
		if v == "" || strings.HasPrefix(v, filtered) || strings.HasPrefix(v, `"`+filtered) || strings.HasPrefix(v, jwtMark) {
			continue
		}
		b.WriteString(s[last:end])
		if q := s[end]; q == '"' || q == '\'' {
			b.WriteByte(q)
			b.WriteString(filtered)
			b.WriteByte(q)
		} else {
			b.WriteString(filtered)
		}
		last = vEnd
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// valueEnd is the end of the value starting at i.
func valueEnd(s string, i, mode int) int {
	if q := s[i]; q == '"' || q == '\'' {
		for j := i + 1; j < len(s); j++ {
			if s[j] == '\\' {
				j++
				continue
			}
			if s[j] == q {
				return j + 1
			}
		}
		return len(s)
	}
	stop := " \t\r\n\"'&,;)]}<>"
	switch mode {
	case maskField:
		stop = "\r\n&,;"
	case maskLine:
		stop = "\r\n"
	}
	if j := strings.IndexAny(s[i:], stop); j >= 0 {
		return i + j
	}
	return len(s)
}

// maskPostgres masks the values of Postgres DETAIL texts ("Key (cols)=(values) already exists.", "Failing row
// contains (values)."); the column names stay.
func maskPostgres(s string) string {
	if !strings.Contains(s, ")=(") && !strings.Contains(s, pgFailingRow) {
		return s
	}
	if ms := pgKeyRe.FindAllStringIndex(s, -1); ms != nil {
		var b strings.Builder
		last := 0
		for _, m := range ms {
			if m[0] < last {
				continue
			}
			end := closingOnLine(s, m[1], []string{") already exists", ") is not present", ") conflicts with", ") is still referenced"})
			b.WriteString(s[last:m[1]])
			b.WriteString(filtered)
			last = end
		}
		b.WriteString(s[last:])
		s = b.String()
	}
	for from := 0; ; {
		i := strings.Index(s[from:], pgFailingRow)
		if i < 0 {
			return s
		}
		start := from + i + len(pgFailingRow)
		s = s[:start] + filtered + s[closingOnLine(s, start, nil):]
		from = start + len(filtered)
	}
}

// closingOnLine is the index of the ")" that closes a value starting at i: the first known suffix on the line, else
// the line's last ")", else the end of the line.
func closingOnLine(s string, i int, suffixes []string) int {
	line := len(s)
	if j := strings.IndexAny(s[i:], "\r\n"); j >= 0 {
		line = i + j
	}
	seg := s[i:line]
	for _, suf := range suffixes {
		if j := strings.Index(seg, suf); j >= 0 {
			return i + j
		}
	}
	if j := strings.LastIndexByte(seg, ')'); j >= 0 {
		return i + j
	}
	return line
}

func isIPv6Byte(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') || c == ':' || c == '.'
}

func isWordByte(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

// replaceIPv6 replaces every IPv6 address (also IPv4-mapped, with an optional %zone) with [ip]. Candidates are maximal
// runs of hex digits, colons and dots with at least two colons that are not part of a longer word; net.ParseIP decides.
func replaceIPv6(s string) string {
	var b strings.Builder
	last := 0
	for i := 0; i < len(s); {
		if !isIPv6Byte(s[i]) || (i > 0 && isWordByte(s[i-1])) {
			i++
			continue
		}
		j := i
		for j < len(s) && isIPv6Byte(s[j]) {
			j++
		}
		// A trailing dot or a single trailing colon is punctuation ("at fe80::1." / "2001:db8::1:"), not the address.
		k := j
		for k-i > 2 && (s[k-1] == '.' || (s[k-1] == ':' && s[k-2] != ':')) {
			k--
		}
		end := k
		switch {
		case k == j && j < len(s) && s[j] == '%': // zone: fe80::1%eth0
			end = j + 1
			for end < len(s) && (isWordByte(s[end]) || s[end] == '-') {
				end++
			}
		case k == j && j < len(s) && isWordByte(s[j]): // part of a longer word
			i = j
			continue
		}
		cand := s[i:k]
		if strings.Count(cand, ":") >= 2 && strings.ContainsAny(cand, "0123456789abcdefABCDEF") && net.ParseIP(cand) != nil {
			b.WriteString(s[last:i])
			b.WriteString(ipMark)
			last, i = end, end
			continue
		}
		i = j
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// scrubKey masks e-mail addresses used as keys (map keys, attribute names built from data).
func scrubKey(k string) string {
	if strings.Contains(k, "@") || strings.Contains(k, "%40") {
		return emailRe.ReplaceAllString(k, emailMark)
	}
	return k
}

// capRunes cuts s to at most n characters, marking the cut.
func capRunes(s string, n int) string {
	if len(s) <= n { // bytes ≥ runes
		return s
	}
	i, count := 0, 0
	for i < len(s) && count < n {
		_, size := utf8.DecodeRuneInString(s[i:])
		i += size
		count++
	}
	if i >= len(s) {
		return s
	}
	return s[:i] + truncatedMark
}
