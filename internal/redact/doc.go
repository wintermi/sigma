// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

// Package redact contains helpers for removing secrets from diagnostics.
package redact

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const replacement = "[redacted]"

var (
	authorizationLinePattern = regexp.MustCompile(`(?im)^([ \t]*authorization[ \t]*:[ \t]*)(?:bearer|basic|api-key|apikey)?[ \t]*[^\r\n]+`)
	bearerPattern            = regexp.MustCompile(`(?i)\bbearer[ \t]+[A-Za-z0-9._~+/=-]+`)
	cookieLinePattern        = regexp.MustCompile(`(?im)^([ \t]*(?:cookie|set-cookie)[ \t]*:[ \t]*)[^\r\n]+`)
	jsonSecretPattern        = regexp.MustCompile(`(?i)("(?:(?:api[_-]?key)|(?:access[_-]?token)|(?:refresh[_-]?token)|(?:id[_-]?token)|(?:client[_-]?secret)|(?:device[_-]?code)|(?:user[_-]?code)|(?:secret[_-]?access[_-]?key)|(?:session[_-]?token)|(?:provider[_-]?signature)|authorization|cookie|signature)"[ \t\r\n]*:[ \t\r\n]*)("[^"\\]*(?:\\[\s\S][^"\\]*)*(?:"|\\?\z)|null|true|false|-?[0-9]+(?:\.[0-9]+)?)`)
	querySecretPattern       = regexp.MustCompile(`(?i)([?&](?:api[_-]?key|access[_-]?token|refresh[_-]?token|id[_-]?token|client[_-]?secret|device[_-]?code|user[_-]?code|signature|sig|x-amz-signature|x-amz-credential|x-amz-security-token|x-goog-signature|x-goog-credential|x-goog-security-token|awsaccesskeyid)=)[^&#\s]+`)
	formSecretPattern        = regexp.MustCompile(`(?i)\b(api[_-]?key|access[_-]?token|refresh[_-]?token|id[_-]?token|client[_-]?secret|device[_-]?code|user[_-]?code)=([^&\s]+)`)
	apiKeyPattern            = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{8,}|sk-proj-[A-Za-z0-9_-]{8,}|AIza[0-9A-Za-z_-]{16,})\b`)
)

// Secret returns a stable placeholder for non-empty secret material.
func Secret(value string) string {
	if value == "" {
		return ""
	}
	return replacement
}

// Credential describes credential material for diagnostics. fields alternates
// secret field names and values; only the names of non-empty fields appear.
func Credential(label string, expiry time.Time, fields ...string) string {
	parts := []string{label}
	if !expiry.IsZero() {
		parts = append(parts, "expiry="+expiry.Format(time.RFC3339))
	}
	for i := 0; i+1 < len(fields); i += 2 {
		if fields[i+1] != "" {
			parts = append(parts, fields[i]+"="+replacement)
		}
	}
	return strings.Join(parts, " ")
}

// Source returns source information with any inline value removed.
func Source(source string) string {
	if source == "" {
		return ""
	}
	if before, _, ok := strings.Cut(source, "="); ok {
		return strings.TrimSpace(before) + "=" + replacement
	}
	return source
}

// String removes known credential shapes from a diagnostic string.
func String(value string) string {
	if value == "" {
		return ""
	}
	if redacted, ok := redactJSON(value); ok {
		value = redacted
	}
	if strings.IndexByte(value, ':') >= 0 {
		if containsFoldASCII(value, "authorization") {
			value = authorizationLinePattern.ReplaceAllString(value, "${1}"+replacement)
		}
		if containsFoldASCII(value, "cookie") {
			value = cookieLinePattern.ReplaceAllString(value, "${1}"+replacement)
		}
	}
	if containsFoldASCII(value, "bearer") {
		value = bearerPattern.ReplaceAllString(value, "Bearer "+replacement)
	}
	if strings.IndexByte(value, '"') >= 0 && strings.IndexByte(value, ':') >= 0 {
		value = jsonSecretPattern.ReplaceAllString(value, "${1}\""+replacement+"\"")
	}
	if strings.IndexByte(value, '=') >= 0 {
		if strings.IndexByte(value, '?') >= 0 || strings.IndexByte(value, '&') >= 0 {
			value = querySecretPattern.ReplaceAllString(value, "${1}"+replacement)
		}
		value = formSecretPattern.ReplaceAllString(value, "$1="+replacement)
	}
	if strings.Contains(value, "sk-") || strings.Contains(value, "AIza") {
		value = apiKeyPattern.ReplaceAllString(value, replacement)
	}
	return value
}

// TruncatePreview normalizes invalid UTF-8 on an already-redacted string and
// caps it to limit bytes on a UTF-8 rune boundary.
func TruncatePreview(redacted string, limit int) string {
	if redacted == "" {
		return ""
	}
	value := strings.ToValidUTF8(redacted, "\uFFFD")
	if limit <= 0 || len(value) <= limit {
		return value
	}
	for limit > 0 && !utf8.RuneStart(value[limit]) {
		limit--
	}
	return value[:limit] + "..."
}

// Preview redacts value, normalizes invalid UTF-8, and caps it to limit bytes.
func Preview(value string, limit int) string {
	if value == "" {
		return ""
	}
	return TruncatePreview(String(value), limit)
}

// Header redacts sensitive HTTP header values.
func Header(name string, value string) string {
	if isSensitiveHeader(name) {
		return replacement
	}
	return String(value)
}

// Headers returns a cloned header map with sensitive values removed.
func Headers(headers map[string][]string) map[string][]string {
	if len(headers) == 0 {
		return nil
	}
	redacted := make(map[string][]string, len(headers))
	for name, values := range headers {
		redactedValues := make([]string, len(values))
		if isSensitiveHeader(name) {
			for i := range values {
				redactedValues[i] = replacement
			}
		} else {
			for i, value := range values {
				redactedValues[i] = String(value)
			}
		}
		redacted[name] = redactedValues
	}
	return redacted
}

func redactJSON(value string) (string, bool) {
	trimmed := strings.TrimSpace(value)
	if len(trimmed) < 2 {
		return "", false
	}
	first, last := trimmed[0], trimmed[len(trimmed)-1]
	if (first != '{' || last != '}') && (first != '[' || last != ']') {
		return "", false
	}
	var decoded any
	if err := json.Unmarshal([]byte(trimmed), &decoded); err != nil {
		return "", false
	}
	if !redactJSONValue(decoded) {
		return "", false
	}
	encoded, err := json.Marshal(decoded)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func redactJSONValue(value any) bool {
	changed := false
	switch typed := value.(type) {
	case map[string]any:
		for key, nested := range typed {
			if isSensitiveField(key) {
				if nested != replacement {
					typed[key] = replacement
					changed = true
				}
				continue
			}
			if redactJSONValue(nested) {
				changed = true
			}
		}
	case []any:
		for _, nested := range typed {
			if redactJSONValue(nested) {
				changed = true
			}
		}
	}
	return changed
}

func isSensitiveHeader(name string) bool {
	name = strings.TrimSpace(name)
	if len(name) < 6 || len(name) > 20 {
		return false
	}
	return strings.EqualFold(name, "authorization") ||
		strings.EqualFold(name, "proxy-authorization") ||
		strings.EqualFold(name, "cookie") ||
		strings.EqualFold(name, "set-cookie") ||
		strings.EqualFold(name, "x-api-key") ||
		strings.EqualFold(name, "api-key") ||
		strings.EqualFold(name, "x-goog-api-key") ||
		strings.EqualFold(name, "cf-aig-authorization")
}

func isSensitiveField(name string) bool {
	name = strings.TrimSpace(name)
	if len(name) < 6 || len(name) > 18 {
		return false
	}
	var buf [18]byte
	for i := range len(name) {
		c := name[i]
		switch {
		case c >= 'A' && c <= 'Z':
			c += 'a' - 'A'
		case c == '-':
			c = '_'
		}
		buf[i] = c
	}
	switch string(buf[:len(name)]) {
	case "api_key", "access_token", "refresh_token", "id_token", "client_secret", "device_code", "user_code", "secret_access_key", "session_token", "provider_signature", "authorization", "cookie", "signature":
		return true
	default:
		return false
	}
}

// containsFoldASCII reports whether s contains lowerSub (which must consist
// solely of lowercase ASCII letters 'a'-'z') ignoring ASCII case.
func containsFoldASCII(s, lowerSub string) bool {
	n := len(lowerSub)
	if len(s) < n {
		return false
	}
	c0 := lowerSub[0]
	limit := len(s) - n
	for i := 0; i <= limit; i++ {
		if s[i]|0x20 != c0 {
			continue
		}
		match := true
		for j := 1; j < n; j++ {
			if s[i+j]|0x20 != lowerSub[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
