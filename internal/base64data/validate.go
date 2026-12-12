// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

// Package base64data validates base64 payloads without decoding them.
package base64data

import (
	"encoding/base64"
	"io"
)

// alphabet marks the bytes of the standard base64 alphabet.
var alphabet = makeAlphabet("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/")

// urlAlphabet marks the bytes of the URL-safe base64 alphabet.
var urlAlphabet = makeAlphabet("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_")

func makeAlphabet(chars string) (table [256]byte) {
	for i := range len(chars) {
		table[chars[i]] = 1
	}
	return table
}

// Validate reports whether data is standard base64, accepting what
// base64.StdEncoding.DecodeString accepts: alphabet characters in groups of
// four, the last group optionally padded with "=" or "==", and CR and LF
// anywhere. It scans without decoding, so checking an image or document in a
// long history on every request costs neither its decoded size nor a decode.
func Validate(data string) error {
	return validate(data, &alphabet)
}

// ValidateURL reports whether data is URL-safe padded base64, accepting what
// base64.URLEncoding.DecodeString accepts without allocating the decoded bytes.
func ValidateURL(data string) error {
	return validate(data, &urlAlphabet)
}

func validate(data string, table *[256]byte) error {
	// symbols counts characters other than CR and LF, padding included.
	symbols, padding := 0, 0
	for i := 0; i < len(data); {
		if padding == 0 {
			// Skip runs of alphabet characters eight at a time.
			start := i
			for i+8 <= len(data) && table[data[i]]&table[data[i+1]]&table[data[i+2]]&table[data[i+3]]&
				table[data[i+4]]&table[data[i+5]]&table[data[i+6]]&table[data[i+7]] != 0 {
				i += 8
			}
			symbols += i - start
			if i == len(data) {
				break
			}
		}
		switch c := data[i]; {
		case c == '\r' || c == '\n':
		case c == '=':
			// Padding fills only the third and fourth places of a group.
			if symbols%4 < 2 {
				return base64.CorruptInputError(i)
			}
			padding++
			symbols++
		case padding == 0 && table[c] != 0:
			symbols++
		default:
			return base64.CorruptInputError(i)
		}
		i++
	}
	if symbols%4 != 0 {
		return io.ErrUnexpectedEOF
	}
	return nil
}
