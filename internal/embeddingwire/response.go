// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package embeddingwire

import (
	"bytes"
	"errors"
	"io"
	"net/http"
)

// ErrResponseTooLarge identifies a successful response exceeding the decoding bound.
var ErrResponseTooLarge = errors.New("embedding response exceeds 256 MiB limit")

const maxPreallocResponseBytes = 16 << 20

// ReadResponse bounds successful vector responses separately from error bodies.
// The extra byte distinguishes an oversized success from malformed JSON.
func ReadResponse(resp *http.Response) ([]byte, error) {
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return readBounded(resp.Body, 16<<20, resp.ContentLength, false)
	}
	if resp.ContentLength <= 0 {
		return readResponse(resp.Body, 256<<20)
	}
	return readBounded(resp.Body, 256<<20, resp.ContentLength, true)
}

func readResponse(reader io.Reader, limit int64) ([]byte, error) {
	return readBounded(reader, limit, -1, true)
}

func readBounded(reader io.Reader, limit int64, contentLength int64, errorOnOverflow bool) ([]byte, error) {
	readLimit := limit
	if errorOnOverflow {
		readLimit = limit + 1
	}
	var buf bytes.Buffer
	if contentLength > 0 {
		hint := min(contentLength, readLimit, maxPreallocResponseBytes)
		buf.Grow(int(hint))
	}
	if _, err := buf.ReadFrom(io.LimitReader(reader, readLimit)); err != nil {
		return nil, err //nolint:wrapcheck // Preserve underlying transport/context read errors identically to io.ReadAll.
	}
	body := buf.Bytes()
	if errorOnOverflow && int64(len(body)) > limit {
		return nil, ErrResponseTooLarge
	}
	return body, nil
}
