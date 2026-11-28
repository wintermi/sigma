// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package streamblocks

import (
	"runtime"
	"strings"
	"testing"
	"time"
)

// A long streamed argument, such as a file written through a tool call, must
// not re-parse the whole accumulated text on every delta.
func TestToolCallPartialDecodeStaysLinearForLongArguments(t *testing.T) {
	t.Parallel()

	raw := `{"path":"main.go","content":"` + strings.Repeat("x", 256<<10) + `"}`
	var call ToolCall
	start := time.Now()
	for offset := 0; offset < len(raw); offset += 32 {
		delta := raw[offset:min(offset+32, len(raw))]
		call.AppendArguments(delta)
		_ = call.Partial(delta, ToolPartialArgumentsText)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("streaming %d argument bytes took %s", len(raw), elapsed)
	}
	arguments, ok := call.ToolCall().Arguments.(map[string]any)
	if !ok || len(arguments["content"].(string)) != 256<<10 {
		t.Fatalf("final arguments were not fully decoded: %T", call.ToolCall().Arguments)
	}
}

// streamToolArguments streams total bytes of tool arguments in 4-byte deltas,
// as OpenAI sends them, and returns the bytes allocated.
func streamToolArguments(total int) uint64 {
	raw := `{"content":"` + strings.Repeat("x", total-14) + `"}`
	var call ToolCall
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for offset := 0; offset < len(raw); offset += 4 {
		delta := raw[offset:min(offset+4, len(raw))]
		call.AppendArguments(delta)
		_ = call.Partial(delta, ToolPartialArgumentsText)
	}
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// Arguments of a few KiB, streamed in small deltas, must also cost memory in
// proportion to their length. Before the fix every delta up to 16 KiB
// re-parsed the whole text, so a 16 KiB argument allocated about 450 MB. Not
// parallel: it measures process-wide allocation.
func TestToolCallPartialDecodeStaysLinearForSmallDeltas(t *testing.T) {
	small := streamToolArguments(4 << 10)
	large := streamToolArguments(16 << 10)
	if ratio := float64(large) / float64(small); ratio > 8 {
		t.Fatalf("4x the arguments allocated %.1fx the memory, want linear growth", ratio)
	}
}

func TestToolCallPartialDecodesShortArgumentsOnEveryDelta(t *testing.T) {
	t.Parallel()

	var call ToolCall
	for _, delta := range []string{`{"query":"we`, `ather"`, `,"days":3}`} {
		call.AppendArguments(delta)
	}
	decoded, ok := call.DecodePartialArguments()
	if !ok || decoded.(map[string]any)["query"] != "weather" {
		t.Fatalf("partial arguments = %v, %v", decoded, ok)
	}

	call.SetArguments(`{"q":1}`)
	decoded, ok = call.DecodePartialArguments()
	if !ok || decoded.(map[string]any)["q"] == nil {
		t.Fatalf("replaced arguments = %v, %v", decoded, ok)
	}
}

// Every event copies the decoded arguments it carries, so a long argument
// must not attach them on every delta: they are attached only when the
// amortized decode refreshes, while argumentsText stays current.
func TestToolCallPartialAttachesDecodedArgumentsOnlyWhenRefreshed(t *testing.T) {
	t.Parallel()

	raw := `{"content":"` + strings.Repeat("x", 256<<10) + `"}`
	var call ToolCall
	deltas, attached := 0, 0
	for offset := 0; offset < len(raw); offset += 32 {
		delta := raw[offset:min(offset+32, len(raw))]
		call.AppendArguments(delta)
		partial := call.Partial(delta, ToolPartialArgumentsText)
		deltas++
		if _, ok := partial.ProviderMetadata["arguments"]; ok {
			attached++
		}
		if partial.ProviderMetadata["argumentsText"] != call.ArgumentsText() {
			t.Fatal("argumentsText lags the accumulated arguments")
		}
	}
	// Short arguments refresh on every delta; beyond the eager limit they
	// refresh after growing by an eighth.
	if limit := partialDecodeEagerLimit/32 + 64; attached > limit {
		t.Fatalf("decoded arguments attached to %d of %d deltas, want at most %d", attached, deltas, limit)
	}
}
