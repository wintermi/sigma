// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package base64data

import (
	"encoding/base64"
	"math/rand/v2"
	"runtime"
	"strings"
	"testing"
)

// Payload builders replaced a full decode with Validate, so it must accept and
// reject exactly the inputs DecodeString does.
func TestValidateMatchesDecodeString(t *testing.T) {
	t.Parallel()

	large := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("image bytes ", 10_000)))
	// Padding that ends exactly at a 1 KiB boundary, where a streaming decoder
	// starts a new chunk, is still padding in the middle of the data.
	paddedAtChunk := strings.Repeat("A", 1020) + "AA==" + "AAAA"
	wrapped := strings.ReplaceAll(large[:1000], "A", "A\r\n")
	for _, data := range []string{
		"", "AA==", "AAA=", "AAAA", "aGVsbG8=", "aGVs\nbG8=", "aGVs\r\nbG8=", large, paddedAtChunk, wrapped,
		"A", "AA", "AA=", "AA==AA", "AA==\n", "a$==", "aGVsbG8", "aGVsbG8==", "====", "-_8=",
		"AA=\n=", "AAA==", "AAAA=", "AAAAA=", "=AAA", "\n", "AA\x00=", "AAAA\xff", "AAA\x80",
	} {
		_, decodeErr := base64.StdEncoding.DecodeString(data)
		if validateErr := Validate(data); (validateErr == nil) != (decodeErr == nil) {
			t.Fatalf("Validate(%q) = %v, DecodeString error = %v; want the same verdict", data, validateErr, decodeErr)
		}
		_, urlDecodeErr := base64.URLEncoding.DecodeString(data)
		if validateErr := ValidateURL(data); (validateErr == nil) != (urlDecodeErr == nil) {
			t.Fatalf("ValidateURL(%q) = %v, URLEncoding.DecodeString error = %v; want the same verdict", data, validateErr, urlDecodeErr)
		}
	}
}

// Random strings over the base64 alphabet, padding, line breaks, and invalid
// bytes must get DecodeString's verdict.
func TestValidateMatchesDecodeStringOnRandomInput(t *testing.T) {
	t.Parallel()

	const symbols = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/====\r\n-_ \x00\xff"
	random := rand.New(rand.NewPCG(1, 2))
	buffer := make([]byte, 0, 40)
	for range 200_000 {
		buffer = buffer[:0]
		for range random.IntN(cap(buffer)) {
			// Mostly alphabet, so valid inputs are common.
			if random.IntN(8) == 0 {
				buffer = append(buffer, symbols[64+random.IntN(len(symbols)-64)])
			} else {
				buffer = append(buffer, symbols[random.IntN(64)])
			}
		}
		data := string(buffer)
		_, decodeErr := base64.StdEncoding.DecodeString(data)
		if validateErr := Validate(data); (validateErr == nil) != (decodeErr == nil) {
			t.Fatalf("Validate(%q) = %v, DecodeString error = %v; want the same verdict", data, validateErr, decodeErr)
		}
		_, urlDecodeErr := base64.URLEncoding.DecodeString(data)
		if validateErr := ValidateURL(data); (validateErr == nil) != (urlDecodeErr == nil) {
			t.Fatalf("ValidateURL(%q) = %v, URLEncoding.DecodeString error = %v; want the same verdict", data, validateErr, urlDecodeErr)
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
