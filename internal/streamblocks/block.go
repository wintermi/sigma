// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package streamblocks

import (
	"strings"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/internal/jsonutil"
)

// ToolPartialMode controls how partial tool-call metadata is exposed.
type ToolPartialMode int

const (
	// ToolPartialArgumentsText preserves raw argument text and adds decoded
	// arguments when the accumulated value or a safe partial object/array can
	// be decoded.
	ToolPartialArgumentsText ToolPartialMode = iota
	// ToolPartialArguments exposes the provider-neutral arguments value,
	// using best-effort decoded arguments while JSON is still incomplete.
	ToolPartialArguments
)

// Text accumulates streamed text for one content block.
type Text struct {
	ContentIndex     int
	Started          bool
	Closed           bool
	ProviderMetadata map[string]any

	text strings.Builder
}

// Append adds delta and returns the full accumulated text.
func (b *Text) Append(delta string) string {
	b.text.WriteString(delta)
	return b.String()
}

// Set replaces the accumulated text.
func (b *Text) Set(text string) {
	b.text.Reset()
	b.text.WriteString(text)
}

// String returns the accumulated text.
func (b *Text) String() string {
	return b.text.String()
}

// Thinking accumulates streamed thinking for one content block.
type Thinking struct {
	ContentIndex      int
	Signature         string
	ProviderSignature string
	Redacted          bool
	Started           bool
	Closed            bool

	text strings.Builder
}

// Append adds delta and returns the full accumulated thinking text.
func (b *Thinking) Append(delta string) string {
	b.text.WriteString(delta)
	return b.String()
}

// Set replaces the accumulated thinking text.
func (b *Thinking) Set(text string) {
	b.text.Reset()
	b.text.WriteString(text)
}

// String returns the accumulated thinking text.
func (b *Thinking) String() string {
	return b.text.String()
}

// ToolCall accumulates streamed tool-call identity and argument fragments.
type ToolCall struct {
	ContentIndex      int
	ProviderSignature string
	ProviderMetadata  map[string]any
	Started           bool
	Closed            bool

	id        string
	name      string
	arguments strings.Builder

	decodedText string
	decoded     any
	decodedOK   bool

	partialLen int
	partial    any
	partialOK  bool
}

// SetID replaces the tool-call id when value is non-empty.
func (c *ToolCall) SetID(value string) {
	if value != "" {
		c.id = value
	}
}

// ID returns the accumulated tool-call id.
func (c *ToolCall) ID() string {
	return c.id
}

// SetName replaces the tool-call name when value is non-empty.
func (c *ToolCall) SetName(value string) {
	if value != "" {
		c.name = value
	}
}

// Name returns the accumulated tool-call name.
func (c *ToolCall) Name() string {
	return c.name
}

// AppendArguments adds an argument fragment.
func (c *ToolCall) AppendArguments(delta string) {
	if delta == "" {
		return
	}
	c.arguments.WriteString(delta)
	c.decodedText = ""
	c.decoded = nil
	c.decodedOK = false
}

// SetArguments replaces the accumulated argument text.
func (c *ToolCall) SetArguments(arguments string) {
	c.arguments.Reset()
	c.arguments.WriteString(arguments)
	c.decodedText = ""
	c.decoded = nil
	c.decodedOK = false
	c.partialLen = 0
	c.partial = nil
	c.partialOK = false
}

// ArgumentsText returns the accumulated raw argument text.
func (c *ToolCall) ArgumentsText() string {
	return c.arguments.String()
}

// Partial builds the public partial tool-call payload for the accumulated state.
func (c *ToolCall) Partial(argumentsDelta string, mode ToolPartialMode) *sigma.PartialToolCall {
	partial := &sigma.PartialToolCall{
		ID:                c.id,
		Name:              c.name,
		ArgumentsDelta:    argumentsDelta,
		ProviderSignature: c.ProviderSignature,
	}
	switch mode {
	case ToolPartialArgumentsText:
		if arguments := c.ArgumentsText(); arguments != "" {
			metadata := map[string]any{"argumentsText": arguments}
			// Decoded arguments are attached only when refreshed: each event
			// copies them, and copying a reused value on every delta would make
			// long arguments quadratic. argumentsText is always current.
			if decoded, ok, fresh := c.decodePartialArguments(); ok && fresh {
				metadata["arguments"] = decoded
			}
			for key, value := range c.ProviderMetadata {
				metadata[key] = value
			}
			partial.ProviderMetadata = metadata
		} else if len(c.ProviderMetadata) > 0 {
			partial.ProviderMetadata = copyAnyMap(c.ProviderMetadata)
		}
	case ToolPartialArguments:
		partial.ProviderMetadata = make(map[string]any)
		if arguments := c.ArgumentsText(); arguments != "" {
			partial.ProviderMetadata["argumentsText"] = arguments
		}
		if decoded, ok, fresh := c.decodePartialArguments(); ok && fresh {
			partial.ProviderMetadata["arguments"] = decoded
		}
		for key, value := range c.ProviderMetadata {
			partial.ProviderMetadata[key] = value
		}
	}
	return partial
}

// ToolCall returns the final public tool-call value.
func (c *ToolCall) ToolCall() sigma.ToolCall {
	return sigma.ToolCall{
		ID:                c.id,
		Name:              c.name,
		Arguments:         c.ArgumentsValue(),
		ProviderSignature: c.ProviderSignature,
		ProviderMetadata:  copyAnyMap(c.ProviderMetadata),
	}
}

// ArgumentsValue returns decoded arguments, an empty object for empty arguments,
// or the raw text while arguments are invalid/incomplete JSON.
func (c *ToolCall) ArgumentsValue() any {
	if decoded, ok := c.DecodeArguments(); ok {
		return decoded
	}
	if arguments := c.ArgumentsText(); arguments != "" {
		return arguments
	}
	return map[string]any{}
}

// DecodeArguments decodes accumulated arguments only when callers need the
// structured value, caching the result until the argument text changes.
// Invalid escapes and raw control characters inside strings are repaired.
func (c *ToolCall) DecodeArguments() (any, bool) {
	arguments := c.ArgumentsText()
	if arguments == "" {
		return map[string]any{}, true
	}
	if c.decodedText == arguments {
		return c.decoded, c.decodedOK
	}
	var decoded any
	err := jsonutil.Decode([]byte(arguments), &decoded)
	if err != nil {
		// Repair invalid escapes and raw control characters inside strings
		// without completing truncated JSON.
		if repaired := repairJSON(arguments); repaired != arguments {
			decoded = nil
			err = jsonutil.Decode([]byte(repaired), &decoded)
		}
	}
	c.decodedText = arguments
	c.decoded = decoded
	c.decodedOK = err == nil
	return decoded, err == nil
}

// partialDecodeEagerLimit is the argument size up to which streaming metadata
// is decoded on every delta. Each decode re-parses the accumulated text, so
// longer arguments refresh it after growing by an eighth, keeping the total
// work linear instead of quadratic. Deltas can be a few bytes, so the limit
// stays small: at 16 KiB a single tool call cost hundreds of milliseconds.
const partialDecodeEagerLimit = 1 << 10

// DecodePartialArguments decodes valid JSON arguments, or a conservative
// completion of an object/array fragment for streaming metadata. Beyond
// partialDecodeEagerLimit the result may lag the latest deltas.
func (c *ToolCall) DecodePartialArguments() (any, bool) {
	decoded, ok, _ := c.decodePartialArguments()
	return decoded, ok
}

// decodePartialArguments also reports whether the result was decoded now
// rather than reused from an earlier delta.
func (c *ToolCall) decodePartialArguments() (any, bool, bool) {
	arguments := c.ArgumentsText()
	if length := len(arguments); length > partialDecodeEagerLimit && c.partialLen > 0 && length-c.partialLen < c.partialLen/8 {
		return c.partial, c.partialOK, false
	}
	decoded, ok := c.decodeOpenArguments(arguments)
	c.partialLen, c.partial, c.partialOK = len(arguments), decoded, ok
	return decoded, ok, true
}

// decodeOpenArguments decodes arguments, or a conservative completion of an
// object or array fragment the stream has not closed yet. A fragment cannot
// decode as it stands, so it is completed first rather than after a failed
// decode and a second repair pass.
func (c *ToolCall) decodeOpenArguments(arguments string) (any, bool) {
	input := strings.TrimSpace(arguments)
	if input == "" {
		return map[string]any{}, true
	}
	if input[0] != '{' && input[0] != '[' {
		return c.DecodeArguments()
	}
	repaired := repairJSON(input)
	completed, ok := completePartialJSON(repaired)
	if !ok {
		return nil, false
	}
	// Completion only appends, so equal lengths mean the text closes itself.
	// It may still fail as it stands when trimming removed Unicode whitespace
	// that JSON rejects; the trimmed text is decoded below.
	if len(completed) == len(repaired) {
		if decoded, ok := c.DecodeArguments(); ok {
			return decoded, true
		}
	}
	var decoded any
	if err := jsonutil.Decode([]byte(completed), &decoded); err != nil {
		return nil, false
	}
	return decoded, true
}

func copyAnyMap(values map[string]any) map[string]any {
	if len(values) == 0 {
		return nil
	}
	out := make(map[string]any, len(values))
	for key, value := range values {
		out[key] = value
	}
	return out
}
