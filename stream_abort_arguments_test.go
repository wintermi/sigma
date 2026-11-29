// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"context"
	"strings"
	"testing"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/internal/streamblocks"
)

// Past 1 KiB, parsers refresh decoded partial arguments only after the text
// grows by an eighth. An aborted stream's final message must carry the
// arguments the stream received, not the last refreshed decode, whether the
// abort comes after the arguments close or in the middle of them.
func TestAbortedStreamFinalCarriesLatestToolArguments(t *testing.T) {
	t.Parallel()
	content := strings.Repeat("x", 3000)
	for _, tc := range []struct{ name, arguments string }{
		{"closed", `{"content":"` + content + `"}`},
		{"open", `{"content":"` + content},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			final := abortAfterToolArguments(t, tc.arguments)
			got, _ := final.Content[0].ToolArguments.(map[string]any)
			if text, _ := got["content"].(string); text != content {
				t.Fatalf("final content argument has %d bytes, want the %d streamed", len(text), len(content))
			}
		})
	}
}

// abortAfterToolArguments streams arguments for one tool call in 16-byte
// deltas, as parsers do, aborts the stream, and returns its final message.
func abortAfterToolArguments(t *testing.T, arguments string) sigma.AssistantMessage {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	stream, writer := sigma.NewStream(ctx)
	defer stream.Close()
	go func() {
		for range stream.Events() {
		}
	}()

	index := 0
	call := &streamblocks.ToolCall{}
	call.SetID("call_1")
	call.SetName("write")
	if err := writer.Emit(ctx, sigma.Event{Kind: sigma.EventKindToolCallStart, ContentIndex: &index, PartialToolCall: call.Partial("", streamblocks.ToolPartialArgumentsText)}); err != nil {
		t.Fatal(err)
	}
	for start := 0; start < len(arguments); start += 16 {
		delta := arguments[start:min(start+16, len(arguments))]
		call.AppendArguments(delta)
		if err := writer.Emit(ctx, sigma.Event{Kind: sigma.EventKindToolCallDelta, ContentIndex: &index, PartialToolCall: call.Partial(delta, streamblocks.ToolPartialArgumentsText)}); err != nil {
			t.Fatal(err)
		}
	}
	cancel()
	<-stream.Done()

	final, ok := stream.Final()
	if !ok || len(final.Content) != 1 {
		t.Fatalf("final = %#v, %v; want one tool-call block", final, ok)
	}
	return final
}
