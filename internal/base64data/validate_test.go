// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package base64data

import (
	"encoding/base64"
	"runtime"
	"strings"
	"testing"
)

// Payload builders replaced a full decode with Validate, so it must accept and
// reject exactly the inputs DecodeString does.
func TestValidateMatchesDecodeString(t *testing.T) {
	t.Parallel()

	large := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("image bytes ", 10_000)))
	for _, data := range []string{
		"", "AA==", "AAA=", "AAAA", "aGVsbG8=", "aGVs\nbG8=", "aGVs\r\nbG8=", large,
		"A", "AA", "AA=", "AA==AA", "AA==\n", "a$==", "aGVsbG8", "aGVsbG8==", "====", "-_8=",
	} {
		_, decodeErr := base64.StdEncoding.DecodeString(data)
		if validateErr := Validate(data); (validateErr == nil) != (decodeErr == nil) {
			t.Fatalf("Validate(%q) = %v, DecodeString error = %v; want the same verdict", data, validateErr, decodeErr)
		}
	}
}

// Images and documents in a long history are validated on every request, so
// validation must not allocate their decoded size. Before the change each
// check decoded the whole payload. Not parallel: it measures process-wide
// allocation.
func TestValidateDoesNotAllocateTheDecodedSize(t *testing.T) {
	data := base64.StdEncoding.EncodeToString(make([]byte, 4<<20))
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	if err := Validate(data); err != nil {
		t.Fatalf("Validate returned error: %v", err)
	}
	runtime.ReadMemStats(&after)
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 256<<10 {
		t.Fatalf("validating 4 MiB allocated %d bytes, want a fixed-size buffer", allocated)
	}
}
