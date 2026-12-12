// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package anthropic

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/wintermi/sigma"
)

// parseTestMessagesStream parses an SSE body while draining its events.
func parseTestMessagesStream(t *testing.T, body string) (sigma.AssistantMessage, []sigma.Event, error) {
	t.Helper()
	ctx := context.Background()
	stream, writer := sigma.NewStream(ctx)
	defer stream.Close()
	type result struct {
		final sigma.AssistantMessage
		err   error
	}
	done := make(chan result, 1)
	go func() {
		defer writer.Close()
		final, err := parseMessagesStream(ctx, strings.NewReader(body), writer, sigma.Model{ID: "claude-test", Provider: sigma.ProviderAnthropic}, messagesCompat{}, nil, "")
		done <- result{final, err}
	}()
	var events []sigma.Event
	for event := range stream.Events() {
		events = append(events, event)
	}
	got := <-done
	return got.final, events, got.err
}

func anthropicTestEvents(events ...string) string {
	var body strings.Builder
	for _, event := range events {
		body.WriteString("data: " + event + "\n\n")
	}
	return body.String()
}

const anthropicTestMessageStart = `{"type":"message_start","message":{"id":"msg_1","role":"assistant","content":[],"usage":{"input_tokens":1}}}`

// A server-side refusal fallback after output would merge two models' answers
// into one turn, so it must fail rather than complete.
func TestMessagesStreamRejectsMidOutputModelFallback(t *testing.T) {
	t.Parallel()

	_, _, err := parseTestMessagesStream(t, anthropicTestEvents(
		anthropicTestMessageStart,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"I can't help with"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"fallback"}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"content_block_start","index":2,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"Sure, here it is"}}`,
		`{"type":"content_block_stop","index":2}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`,
		`{"type":"message_stop"}`,
	))
	if err == nil || !strings.Contains(err.Error(), "fallback") {
		t.Fatalf("error = %v, want mid-output fallback rejected", err)
	}
}

func TestMessagesStreamSkipsFallbackBeforeOutput(t *testing.T) {
	t.Parallel()

	final, _, err := parseTestMessagesStream(t, anthropicTestEvents(
		anthropicTestMessageStart,
		`{"type":"content_block_start","index":0,"content_block":{"type":"fallback"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Answer"}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`,
		`{"type":"message_stop"}`,
	))
	if err != nil {
		t.Fatalf("parse returned error: %v", err)
	}
	if len(final.Content) != 1 || final.Content[0].Text != "Answer" {
		t.Fatalf("content = %#v, want the single fallback-model answer", final.Content)
	}
}

func TestMessagesStreamUnknownStopReasonsAreTypedErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		reason   string
		overflow bool
	}{
		{reason: "model_context_window_exceeded", overflow: true},
		{reason: "some_future_reason"},
	}
	for _, tt := range tests {
		t.Run(tt.reason, func(t *testing.T) {
			t.Parallel()

			_, _, err := parseTestMessagesStream(t, anthropicTestEvents(
				anthropicTestMessageStart,
				`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
				`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`,
				`{"type":"content_block_stop","index":0}`,
				`{"type":"message_delta","delta":{"stop_reason":"`+tt.reason+`"},"usage":{"output_tokens":1}}`,
				`{"type":"message_stop"}`,
			))
			var providerErr *sigma.ProviderError
			if !errors.As(err, &providerErr) || !strings.Contains(err.Error(), tt.reason) {
				t.Fatalf("error = %v, want typed provider error naming %s", err, tt.reason)
			}
			if errors.Is(err, sigma.ErrContextOverflow) != tt.overflow {
				t.Fatalf("errors.Is(ErrContextOverflow) = %v, want %v", !tt.overflow, tt.overflow)
			}
		})
	}
}

func TestMessagesStreamDropsEmptyTextPlaceholder(t *testing.T) {
	t.Parallel()
	final, events, err := parseTestMessagesStream(t, anthropicTestEvents(
		anthropicTestMessageStart,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":""}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"citations_delta","citation":{"type":"web_search_result_location","url":"https://example.com"}}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Answer"}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"content_block_start","index":2,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_stop","index":2}`,
		`{"type":"content_block_start","index":3,"content_block":{"type":"tool_use","id":"call","name":"read","input":{}}}`,
		`{"type":"content_block_stop","index":3}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":1}}`,
		`{"type":"message_stop"}`,
	))
	if err != nil || len(final.Content) != 2 || final.Content[0].Text != "Answer" || final.Content[1].ToolCallID != "call" {
		t.Fatalf("content %v, error %v", final.Content, err)
	}
	if len(final.Content[0].Citations()) != 1 {
		t.Fatal("lost citation before the first text delta")
	}
	var textStarts, toolStarts int
	for _, event := range events {
		var want int
		switch event.Kind {
		case sigma.EventKindTextStart, sigma.EventKindTextDelta, sigma.EventKindTextEnd:
			if event.Kind == sigma.EventKindTextStart {
				textStarts++
			}
		case sigma.EventKindToolCallStart, sigma.EventKindToolCallDelta, sigma.EventKindToolCallEnd:
			want = 1
			if event.Kind == sigma.EventKindToolCallStart {
				toolStarts++
			}
		default:
			continue
		}
		if event.ContentIndex == nil || *event.ContentIndex != want {
			t.Fatalf("%s does not identify final block %d: %+v", event.Kind, want, event)
		}
	}
	if textStarts != 1 || toolStarts != 1 {
		t.Fatalf("got %d text starts and %d tool starts", textStarts, toolStarts)
	}
}

func TestMessagesStreamHostedResultAfterEmptyPlaceholder(t *testing.T) {
	t.Parallel()
	final, events, err := parseTestMessagesStream(t, anthropicTestEvents(
		anthropicTestMessageStart,
		`{"type":"content_block_start","index":0,"content_block":{"type":"server_tool_use","id":"srv_1","name":"web_search","input":{}}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"content_block_start","index":2,"content_block":{"type":"web_search_tool_result","tool_use_id":"srv_1","content":[]}}`,
		`{"type":"content_block_stop","index":2}`,
		`{"type":"content_block_start","index":3,"content_block":{"type":"text","text":"Answer"}}`,
		`{"type":"content_block_stop","index":3}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`,
		`{"type":"message_stop"}`,
	))
	if err != nil {
		t.Fatal(err)
	}
	if len(final.Content) != 3 || final.Content[1].ProviderMetadata[hostedReplayKey] == nil || final.Content[2].Text != "Answer" {
		t.Fatalf("lost hosted result anchor: %v", final.Content)
	}
	for _, event := range events {
		if event.Kind == sigma.EventKindTextDelta && (event.ContentIndex == nil || *event.ContentIndex != 2) {
			t.Fatalf("wrong text index after hosted result: %+v", event)
		}
	}
	replay, err := anthropicReplayContent(sigma.Message{Role: sigma.RoleAssistant, Content: final.Content}, messagesCompat{})
	if err != nil || len(replay) != 3 || replay[1]["tool_use_id"] != "srv_1" {
		t.Fatalf("lost hosted result: %v, %v", replay, err)
	}
}
