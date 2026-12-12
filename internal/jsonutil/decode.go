// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

// Package jsonutil decodes provider JSON without rounding untyped numbers.
package jsonutil

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"strings"
	"sync"
)

const maxPooledDecodeBytes = 64 << 10

type pooledDecoder struct {
	reader sliceReader
	dec    *json.Decoder
}

type sliceReader struct {
	b         []byte
	s         string
	pos       int
	streamPos int64
	sentNL    bool
	isStr     bool
}

func (r *sliceReader) resetBytes(data []byte) {
	r.b = data
	r.s = ""
	r.pos = 0
	r.sentNL = false
	r.isStr = false
}

func (r *sliceReader) resetString(data string) {
	r.b = nil
	r.s = data
	r.pos = 0
	r.sentNL = false
	r.isStr = true
}

func (r *sliceReader) clear() {
	r.b = nil
	r.s = ""
}

func (r *sliceReader) Read(p []byte) (int, error) {
	var n int
	if r.isStr {
		if r.pos < len(r.s) {
			n = copy(p, r.s[r.pos:])
			r.pos += n
			r.streamPos += int64(n)
			return n, nil
		}
	} else if r.pos < len(r.b) {
		n = copy(p, r.b[r.pos:])
		r.pos += n
		r.streamPos += int64(n)
		return n, nil
	}
	// Trailing virtual newline lets json.Decoder delimit scalar values without
	// encountering io.EOF so the decoder stays reusable.
	if !r.sentNL && len(p) > 0 {
		p[0] = '\n'
		r.sentNL = true
		r.streamPos++
		return 1, nil
	}
	return 0, io.EOF
}

var (
	decoderPool = sync.Pool{
		New: func() any {
			return newPooledDecoder(false)
		},
	}
	strictDecoderPool = sync.Pool{
		New: func() any {
			return newPooledDecoder(true)
		},
	}
)

func newPooledDecoder(strict bool) *pooledDecoder {
	p := &pooledDecoder{}
	p.dec = json.NewDecoder(&p.reader)
	p.dec.UseNumber()
	if strict {
		p.dec.DisallowUnknownFields()
	}
	return p
}

// Decode reads exactly one JSON value, preserving untyped numbers as json.Number.
func Decode(data []byte, out any) error {
	return decodePooledBytes(data, out, false)
}

// DecodeStrict reads exactly one JSON value, preserving untyped numbers as
// json.Number and rejecting unknown struct fields.
func DecodeStrict(data []byte, out any) error {
	return decodePooledBytes(data, out, true)
}

// DecodeString is Decode for a string, which it reads without copying.
func DecodeString(data string, out any) error {
	return decodePooledString(data, out)
}

func decodePooledBytes(data []byte, out any, strict bool) error {
	if len(data) > maxPooledDecodeBytes {
		return decodeFresh(bytes.NewReader(data), out, strict)
	}
	pool := &decoderPool
	if strict {
		pool = &strictDecoderPool
	}
	p, ok := pool.Get().(*pooledDecoder)
	if !ok || p == nil {
		p = newPooledDecoder(strict)
	}
	startOffset := p.reader.streamPos
	p.reader.resetBytes(data)
	err := p.dec.Decode(out)
	if err != nil {
		p.reader.clear()
		if startOffset == 0 {
			return err
		}
		return decodeFresh(bytes.NewReader(data), out, strict)
	}
	consumed := p.dec.InputOffset() - startOffset
	if consumed < 0 || !bytesAllJSONSpace(data, consumed) {
		p.reader.clear()
		return decodeFresh(bytes.NewReader(data), out, strict)
	}
	p.reader.clear()
	pool.Put(p)
	return nil
}

func decodePooledString(data string, out any) error {
	if len(data) > maxPooledDecodeBytes {
		return decodeFresh(strings.NewReader(data), out, false)
	}
	p, ok := decoderPool.Get().(*pooledDecoder)
	if !ok || p == nil {
		p = newPooledDecoder(false)
	}
	startOffset := p.reader.streamPos
	p.reader.resetString(data)
	err := p.dec.Decode(out)
	if err != nil {
		p.reader.clear()
		if startOffset == 0 {
			return err
		}
		return decodeFresh(strings.NewReader(data), out, false)
	}
	consumed := p.dec.InputOffset() - startOffset
	if consumed < 0 || !stringAllJSONSpace(data, consumed) {
		p.reader.clear()
		return decodeFresh(strings.NewReader(data), out, false)
	}
	p.reader.clear()
	decoderPool.Put(p)
	return nil
}

func bytesAllJSONSpace(data []byte, from int64) bool {
	if from >= int64(len(data)) {
		return true
	}
	for _, b := range data[from:] {
		if b != ' ' && b != '\t' && b != '\r' && b != '\n' {
			return false
		}
	}
	return true
}

func stringAllJSONSpace(data string, from int64) bool {
	if from >= int64(len(data)) {
		return true
	}
	for i := int(from); i < len(data); i++ {
		b := data[i]
		if b != ' ' && b != '\t' && b != '\r' && b != '\n' {
			return false
		}
	}
	return true
}

func decodeFresh(r io.Reader, out any, strict bool) error {
	decoder := json.NewDecoder(r)
	decoder.UseNumber()
	if strict {
		decoder.DisallowUnknownFields()
	}
	if err := decoder.Decode(out); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err != nil {
			return err
		}
		return errors.New("unexpected trailing JSON value")
	}
	return nil
}

// IsOne reports whether value encodes the JSON number one, including decimal
// and exponent spellings. Strings, null, and rounded near-one values are rejected.
func IsOne(value any) bool {
	data, err := json.Marshal(value)
	if err != nil {
		return false
	}
	var decoded any
	if Decode(data, &decoded) != nil {
		return false
	}
	number, ok := decoded.(json.Number)
	if !ok {
		return false
	}
	value64, err := number.Float64()
	if err != nil || value64 != 1 {
		return false
	}
	rational, ok := new(big.Rat).SetString(string(number))
	return ok && rational.Cmp(big.NewRat(1, 1)) == 0
}
