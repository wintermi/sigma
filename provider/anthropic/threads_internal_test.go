// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package anthropic

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/internal/jsonutil"
)

// A continue builds on the messages and settings the server already holds,
// so any earlier change starts a new thread instead. Cache markers move
// between requests and do not count as a change.
func TestPrepareThreadRequestContinuesOnlyAnUnchangedPrefix(t *testing.T) {
	t.Parallel()
	user := func(text string, cached bool) any {
		block := map[string]any{"type": "text", "text": text}
		if cached {
			block["cache_control"] = map[string]any{"type": "ephemeral"}
		}
		return map[string]any{"role": "user", "content": []any{block}}
	}
	reply := map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "ok"}}}
	systemBlock := func(text string, ttl string) []any {
		cc := map[string]any{"type": "ephemeral"}
		if ttl != "" {
			cc["ttl"] = ttl
		}
		return []any{map[string]any{"type": "text", "text": text, "cache_control": cc}}
	}
	request := func(system any, fallbacks []any, messages ...any) map[string]any {
		req := map[string]any{"model": "claude-test", "system": system, "messages": messages}
		if len(fallbacks) > 0 {
			req["fallbacks"] = fallbacks
		}
		return req
	}
	first := request(systemBlock("Be brief.", ""), nil, user("first", true))
	for _, tt := range []struct {
		name         string
		next         map[string]any
		wantContinue bool
	}{
		{name: "cache marker moved", next: request(systemBlock("Be brief.", ""), nil, user("first", false), reply, user("second", true)), wantContinue: true},
		{name: "earlier message edited", next: request(systemBlock("Be brief.", ""), nil, user("edited", false), reply, user("second", true))},
		{name: "system prompt changed", next: request(systemBlock("Be thorough.", ""), nil, user("first", false), reply, user("second", true))},
		{name: "system cache TTL changed", next: request(systemBlock("Be brief.", "1h"), nil, user("first", false), reply, user("second", true))},
		{name: "fallbacks changed", next: request(systemBlock("Be brief.", ""), []any{map[string]any{"model": "claude-opus-5"}}, user("first", false), reply, user("second", true))},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			session := "prefix-" + tt.name
			t.Cleanup(func() { _ = sigma.CleanupSessionResources(session) })
			firstSettings := threadSettings("https://api.anthropic.com/v1/messages", "", first)
			thread := prepareThreadRequest(session, firstSettings, first)
			recordThreadReply(thread, firstSettings, "msg_1", []any{user("first", true), reply})

			settings := threadSettings("https://api.anthropic.com/v1/messages", "", tt.next)
			next := prepareThreadRequest(session, settings, tt.next)
			gotContinue := next.body["thread"].(map[string]any)["type"] == "continue"
			if gotContinue != tt.wantContinue {
				t.Fatalf("thread = %#v, want continue %v", next.body["thread"], tt.wantContinue)
			}
		})
	}
}

// referenceStripCacheControl is how thread hashes removed cache markers before
// they were removed ahead of a single encode: encode, decode, strip, encode.
func referenceStripCacheControl(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var decoded any
	if err := jsonutil.Decode(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	stripped, err := json.Marshal(referenceWithoutCacheControl(decoded))
	if err != nil {
		t.Fatal(err)
	}
	return stripped
}

func referenceWithoutCacheControl(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			if key == "cache_control" {
				continue
			}
			if text, ok := item.(string); ok && key == "content" {
				out[key] = []any{map[string]any{providerToolOptionTypeKey: "text", "text": text}}
				continue
			}
			out[key] = referenceWithoutCacheControl(item)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for index, item := range typed {
			out[index] = referenceWithoutCacheControl(item)
		}
		return out
	default:
		return value
	}
}

// Thread prefixes are hashed from normalized payloads, which are already
// decoded JSON, so removing cache markers before one encode must produce the
// bytes the encode-decode-encode path did, or continuations would stop
// matching their stored hashes.
func TestEncodeWithoutCacheControlMatchesRoundTrip(t *testing.T) {
	t.Parallel()

	payload, err := normalizedPayload(map[string]any{
		"model":  "claude-test",
		"system": []any{map[string]any{"type": "text", "text": "sys <&>", "cache_control": map[string]any{"type": "ephemeral"}}},
		"messages": []any{
			map[string]any{"role": "user", "content": "plain string"},
			map[string]any{"role": "assistant", "content": []any{
				map[string]any{"type": "tool_use", "id": "t1", "name": "read", "input": map[string]any{"n": json.Number("9007199254740993")}, "cache_control": map[string]any{"type": "ephemeral"}},
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []any{payload["messages"], payload["system"], []any{"https://endpoint", payload["model"], payload["system"], nil, "beta"}} {
		var buf bytes.Buffer
		writeCanonicalJSON(&buf, value, true)
		if got, want := buf.String(), string(referenceStripCacheControl(t, value)); got != want {
			t.Fatalf("encoded = %s, want %s", got, want)
		}
	}
}
