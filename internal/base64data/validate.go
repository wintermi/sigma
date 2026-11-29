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
var alphabet = func() (table [256]byte) {
	for _, c := range []byte("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/") {
		table[c] = 1
	}
	return table
}()

// Validate reports whether data is standard base64, accepting what
// base64.StdEncoding.DecodeString accepts: alphabet characters in groups of
// four, the last group optionally padded with "=" or "==", and CR and LF
// anywhere. It scans without decoding, so checking an image or document in a
// long history on every request costs neither its decoded size nor a decode.
func Validate(data string) error {
	// symbols counts characters other than CR and LF, padding included.
	symbols, padding := 0, 0
	for i := 0; i < len(data); {
		if padding == 0 {
			// Skip runs of alphabet characters eight at a time.
			start := i
			for i+8 <= len(data) && alphabet[data[i]]&alphabet[data[i+1]]&alphabet[data[i+2]]&alphabet[data[i+3]]&
				alphabet[data[i+4]]&alphabet[data[i+5]]&alphabet[data[i+6]]&alphabet[data[i+7]] != 0 {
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
		case padding == 0 && alphabet[c] != 0:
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
