// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package jsonutil

import (
	"strings"
	"unicode/utf8"
)

// CompletePartial repairs text and conservatively closes an object or array
// fragment a stream has not finished. Raw control characters and invalid
// escapes inside strings are repaired, an open string is closed, and open
// objects and arrays get their closers. It reports false when the trimmed
// text is not an object or array, or ends where no value can be completed,
// such as after a colon or comma. appended reports whether completion added
// characters; when it did not, the repaired text closes itself.
func CompletePartial(text string) (completed string, appended bool, ok bool) {
	input := strings.TrimSpace(text)
	if input == "" || input[0] != '{' && input[0] != '[' {
		return "", false, false
	}
	return repairAndCompletePartial(input)
}

func repairAndCompletePartial(input string) (completed string, appended bool, ok bool) {
	var closersBuf [16]byte
	closers := closersBuf[:0]
	inString := false
	lastSignificant := byte(0)

	var out strings.Builder
	written := 0

	for index := 0; index < len(input); {
		if inString {
			var closed bool
			index, written, closed = advanceStringByte(input, index, written, &out, 16)
			if closed {
				inString = false
				lastSignificant = '"'
			}
			continue
		}

		c := input[index]
		if c >= utf8.RuneSelf {
			r, size := utf8.DecodeRuneInString(input[index:])
			if r != utf8.RuneError || size != 1 {
				lastSignificant = 1
			}
			index += size
			continue
		}
		index++
		switch c {
		case ' ', '\n', '\r', '\t':
			continue
		case '"':
			inString = true
		case '{':
			closers = append(closers, '}')
			lastSignificant = c
		case '[':
			closers = append(closers, ']')
			lastSignificant = c
		case '}', ']':
			if len(closers) == 0 || closers[len(closers)-1] != c {
				return "", false, false
			}
			closers = closers[:len(closers)-1]
			lastSignificant = c
		default:
			lastSignificant = c
		}
	}

	needQuote := inString
	if needQuote {
		lastSignificant = '"'
	}
	if lastSignificant == ':' || lastSignificant == ',' {
		return "", false, false
	}

	extra := len(closers)
	if needQuote {
		extra++
	}
	if extra == 0 {
		if written == 0 {
			return input, false, true
		}
		out.WriteString(input[written:])
		return out.String(), false, true
	}

	if written == 0 {
		out.Grow(len(input) + extra)
		out.WriteString(input)
	} else {
		out.WriteString(input[written:])
	}
	if needQuote {
		out.WriteByte('"')
	}
	for index := len(closers) - 1; index >= 0; index-- {
		out.WriteByte(closers[index])
	}
	return out.String(), true, true
}

// RepairJSON escapes raw control characters and invalid escapes inside JSON
// strings, leaving everything else as it is.
func RepairJSON(input string) string {
	var out strings.Builder
	written := 0
	inString := false

	for index := 0; index < len(input); {
		if !inString {
			quote := strings.IndexByte(input[index:], '"')
			if quote < 0 {
				break
			}
			index += quote + 1
			inString = true
			continue
		}
		var closed bool
		index, written, closed = advanceStringByte(input, index, written, &out, 8)
		if closed {
			inString = false
		}
	}
	if written == 0 {
		return input
	}
	out.WriteString(input[written:])
	return out.String()
}

func advanceStringByte(input string, index int, written int, out *strings.Builder, growExtra int) (int, int, bool) {
	c := input[index]
	if c >= 0x20 && c != '"' && c != '\\' {
		return index + 1, written, false
	}
	if c == '"' {
		return index + 1, written, true
	}
	if c == '\\' {
		if step := validEscapeLen(input, index); step > 0 {
			return index + step, written, false
		}
		flushBeforeRepair(input, index, written, out, growExtra)
		out.WriteString(`\\`)
		return index + 1, index + 1, false
	}
	flushBeforeRepair(input, index, written, out, growExtra)
	writeEscapedControl(out, rune(c))
	return index + 1, index + 1, false
}

func validEscapeLen(input string, index int) int {
	if index+1 >= len(input) {
		return 0
	}
	next := input[index+1]
	if next == 'u' && index+6 <= len(input) && isHex4(input[index+2:index+6]) {
		return 6
	}
	if isJSONEscape(next) {
		return 2
	}
	return 0
}

func flushBeforeRepair(input string, at int, written int, out *strings.Builder, growExtra int) {
	if out.Cap() == 0 {
		out.Grow(len(input) + growExtra)
	}
	out.WriteString(input[written:at])
}

func isJSONEscape(value byte) bool {
	switch value {
	case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
		return true
	default:
		return false
	}
}

func isHex4(value string) bool {
	if len(value) != 4 {
		return false
	}
	for _, r := range value {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
			return false
		}
	}
	return true
}

func writeEscapedControl(out *strings.Builder, r rune) {
	switch r {
	case '\b':
		out.WriteString(`\b`)
	case '\f':
		out.WriteString(`\f`)
	case '\n':
		out.WriteString(`\n`)
	case '\r':
		out.WriteString(`\r`)
	case '\t':
		out.WriteString(`\t`)
	default:
		const hex = "0123456789abcdef"
		value := int(r)
		out.WriteString(`\u00`)
		out.WriteByte(hex[value>>4])
		out.WriteByte(hex[value&0x0f])
	}
}
