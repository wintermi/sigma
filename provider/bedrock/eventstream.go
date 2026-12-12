// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package bedrock

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
)

const (
	eventStreamReadBufferSize   = 8192
	eventStreamMaxRetainedBytes = 64 << 10
)

type eventStreamFrame struct {
	MessageType   string
	EventType     string
	ContentType   string
	ExceptionType string
	// ErrorCode and ErrorMessage come from :message-type error frames.
	ErrorCode    string
	ErrorMessage string
	Payload      []byte
}

type eventStreamDecoder struct {
	r   *bufio.Reader
	buf []byte
}

func newEventStreamDecoder(r io.Reader) *eventStreamDecoder {
	return &eventStreamDecoder{r: bufio.NewReaderSize(r, eventStreamReadBufferSize)}
}

// Next decodes the next EventStream frame. The returned Payload aliases the
// decoder's internal buffer and is valid only until the next call to Next.
func (d *eventStreamDecoder) Next() (eventStreamFrame, error) {
	var prelude [12]byte
	if _, err := io.ReadFull(d.r, prelude[:]); err != nil {
		return eventStreamFrame{}, fmt.Errorf("eventstream: reading prelude: %w", err)
	}

	totalLen := binary.BigEndian.Uint32(prelude[0:4])
	headersLen := binary.BigEndian.Uint32(prelude[4:8])
	preludeCRC := binary.BigEndian.Uint32(prelude[8:12])
	if got := crc32.ChecksumIEEE(prelude[0:8]); got != preludeCRC {
		return eventStreamFrame{}, fmt.Errorf("eventstream: prelude CRC mismatch: got %08x, want %08x", got, preludeCRC)
	}

	remaining := int(totalLen) - 12 - 4
	const maxFrameSize = 10 * 1024 * 1024
	if remaining < 0 || remaining > maxFrameSize {
		return eventStreamFrame{}, fmt.Errorf("eventstream: invalid total length %d", totalLen)
	}
	if int(headersLen) > remaining {
		return eventStreamFrame{}, fmt.Errorf("eventstream: headers length %d exceeds frame payload %d", headersLen, remaining)
	}

	need := remaining + 4
	var buf []byte
	if need <= eventStreamMaxRetainedBytes {
		if cap(d.buf) < need {
			d.buf = make([]byte, need)
		}
		buf = d.buf[:need]
	} else {
		buf = make([]byte, need)
	}
	if _, err := io.ReadFull(d.r, buf); err != nil {
		return eventStreamFrame{}, fmt.Errorf("eventstream: reading frame body: %w", err)
	}
	messageCRC := binary.BigEndian.Uint32(buf[remaining:])
	// prelude[0:8] already hashed to preludeCRC; continue updating with prelude[8:12] and body.
	crc := crc32.Update(preludeCRC, crc32.IEEETable, prelude[8:12])
	crc = crc32.Update(crc, crc32.IEEETable, buf[:remaining])
	if crc != messageCRC {
		return eventStreamFrame{}, fmt.Errorf("eventstream: message CRC mismatch")
	}

	frame := eventStreamFrame{Payload: buf[headersLen:remaining]}
	if err := parseEventStreamHeaders(buf[:headersLen], &frame); err != nil {
		return eventStreamFrame{}, err
	}
	return frame, nil
}

func parseEventStreamHeaders(headers []byte, frame *eventStreamFrame) error {
	for off := 0; off < len(headers); {
		nameLen := int(headers[off])
		off++
		if off+nameLen > len(headers) {
			return fmt.Errorf("eventstream: header name overflow")
		}
		nameBytes := headers[off : off+nameLen]
		off += nameLen
		if off >= len(headers) {
			return fmt.Errorf("eventstream: missing header type tag")
		}
		typeTag := headers[off]
		off++

		switch typeTag {
		case 7:
			if off+2 > len(headers) {
				return fmt.Errorf("eventstream: string header value length overflow")
			}
			valueLen := int(binary.BigEndian.Uint16(headers[off : off+2]))
			off += 2
			if off+valueLen > len(headers) {
				return fmt.Errorf("eventstream: string header value overflow")
			}
			valueBytes := headers[off : off+valueLen]
			off += valueLen
			assignEventStreamStringHeader(frame, nameBytes, valueBytes)
		case 0, 1:
		case 2:
			off++
		case 3:
			off += 2
		case 4:
			off += 4
		case 5, 8:
			off += 8
		case 9:
			off += 16
		case 6:
			if off+2 > len(headers) {
				return fmt.Errorf("eventstream: bytes header length overflow")
			}
			valueLen := int(binary.BigEndian.Uint16(headers[off : off+2]))
			if off+2+valueLen > len(headers) {
				return fmt.Errorf("eventstream: bytes header value overflows header block")
			}
			off += 2 + valueLen
		default:
			return fmt.Errorf("eventstream: unknown header type tag %d", typeTag)
		}
		if off > len(headers) {
			return fmt.Errorf("eventstream: header overflow")
		}
	}
	return nil
}

func assignEventStreamStringHeader(frame *eventStreamFrame, nameBytes []byte, valueBytes []byte) {
	switch string(nameBytes) {
	case ":message-type":
		frame.MessageType = internEventStreamHeaderValue(valueBytes)
	case ":event-type":
		frame.EventType = internEventStreamHeaderValue(valueBytes)
	case ":content-type":
		frame.ContentType = internEventStreamHeaderValue(valueBytes)
	case ":exception-type":
		frame.ExceptionType = string(valueBytes)
	case ":error-code":
		frame.ErrorCode = string(valueBytes)
	case ":error-message":
		frame.ErrorMessage = string(valueBytes)
	}
}

func internEventStreamHeaderValue(raw []byte) string {
	switch string(raw) {
	case "event":
		return "event"
	case "exception":
		return "exception"
	case "error":
		return "error"
	case "contentBlockDelta":
		return "contentBlockDelta"
	case "contentBlockStart":
		return "contentBlockStart"
	case "contentBlockStop":
		return "contentBlockStop"
	case "messageStart":
		return "messageStart"
	case "messageStop":
		return "messageStop"
	case "metadata":
		return "metadata"
	case "application/json":
		return "application/json"
	default:
		return string(raw)
	}
}
