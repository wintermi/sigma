// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

// Package base64data validates base64 payloads without decoding them whole.
package base64data

import (
	"encoding/base64"
	"io"
	"strings"
)

// Validate reports whether data is standard base64, accepting what
// base64.StdEncoding.DecodeString accepts. It decodes through a fixed-size
// buffer, so checking an image or document in a long history on every request
// does not allocate its decoded size.
func Validate(data string) error {
	_, err := io.Copy(io.Discard, base64.NewDecoder(base64.StdEncoding, strings.NewReader(data)))
	return err //nolint:wrapcheck // callers add their own context
}
